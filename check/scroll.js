// What somebody reads never moves: the real page in Chromium and in WebKit, on a phone
// and in the window, on made-up data. It measures each text that is in sight, on every
// picture of the screen, while a session goes on. More than 1 px is wrong.
//
//	node check/scroll.js            all of it
//	node check/scroll.js turn       only the cases with this in their name
//	ENGINE=webkit node check/scroll.js   only in that browser
//
// It needs Playwright with both browsers and nothing else: no server, no Docker, no agent.
// PAGE takes another page than the one of now, to compare.
const playwright = require('playwright');
const fs = require('fs'), path = require('path');
const page = fs.readFileSync(process.env.PAGE || path.join(__dirname, '..', 'web', 'index.html'), 'utf8'), only = process.argv[2] || '';
const engines = ['chromium', 'webkit'].filter(e => !process.env.ENGINE || e === process.env.ENGINE);
const sizes = {390: {width: 390, height: 844}, 1440: {width: 1440, height: 900}};

// ---- Made-up data ----
const words = 'The order button stands beside the cart on every page of the shop, and it keeps its place when the screen gets small. ';
const say = (n, name, times = 3) => `${name} ${n}. ` + words.repeat(times).trim();
const did = (id, tool, text) => [['tool', {id, tool, text, detail: text}], ['result', {id, ok: true, text: 'ok'}]];
const turn = n => [['user', {id: 'm' + n, text: `Question ${n}. How is the shop today?`}], ['text', {text: `Remark ${n}. I look at it first.`}], ...did('a' + n, 'Read', 'cart.css'), ...did('b' + n, 'Bash', 'npm test'), ...did('c' + n, 'Grep', 'width'),
  ['text', {text: say(n, 'Answer', 2 + n % 4)}], ['done', {ms: 9000}]];
const goes = [['user', {id: 'm99', text: 'Question 99. And now the rest of it?'}], ['text', {text: 'Remark 99. I begin with the cart.'}], ...did('a99', 'Read', 'cart.css'), ...did('b99', 'Bash', 'npm test'), ...did('c99', 'Grep', 'width'), ...did('d99', 'Edit', 'cart.css'),
  ['text', {text: say(99, 'Answer', 4)}], ...did('e99', 'Read', 'order.js'), ['tool', {id: 'f99', tool: 'Bash', text: 'npm run build', detail: 'npm run build'}]];
// The same for a coordinator that starts two sessions, with their cards right above its answer, and that has a short text under them.
const begins = (id, to) => [['tool', {id, tool: 'mcp__workmate__start_session', text: 'a title', detail: 'task: the whole message'}], ['result', {id, ok: true, text: `Started as ${to}. You get a message when it is finished, so do not wait or look for it in this turn.`}]];
const leads = [...goes.slice(0, 8), ['text', {text: say(97, 'Answer', 3)}], ...begins('g98', 'w0'), ...begins('h98', 'w1'), ['text', {text: say(98, 'Answer', 2)}], ...did('e99', 'Read', 'order.js'), ['tool', {id: 'f99', tool: 'Bash', text: 'npm run build', detail: 'npm run build'}]];
const talk = [...Array(24)].flatMap((_, i) => turn(i + 1));

// stand takes the place of the server. W is what the cases do and measure in the page.
function stand({talk, row, size}) {
  const at = Date.now(), all = talk.map(([kind, more], i) => ({seq: i + 1, at: at - 6e5 + i, kind, ...more})), text = new TextEncoder;
  const s = {id: 's1', title: 'Look at the order button', state: 'running', computer: 'c1', folder: '/work', account: 'a1', model: 'm1', updated: at, last: all.length, now: {since: at - 6e4}, ...row};
  const account = {id: 'a1', name: 'personal', kind: 'claude', signedIn: true, models: [{id: 'm1', name: 'Opus 5.6'}]}, json = x => new Response(JSON.stringify(x), {headers: {'Content-Type': 'application/json'}});
  localStorage.clear(); let line;
  const tell = (kind, data) => line.enqueue(text.encode(`event: ${kind}\ndata: ${JSON.stringify(data)}\n\n`));
  window.fetch = async (url, o) => {
    const at = String(url).split('?')[0], before = +/before=(\d+)/.exec(url)?.[1];
    if (o?.method === 'POST') W.posts.push(at.replace('/api/sessions/', ''));
    if (W.breaks && /\/messages$/.test(at)) { if (W.breaks > 1) await new Promise(r => setTimeout(r, W.breaks)); throw new TypeError('no connection') }
    if (at === '/api/me') return json({id: 'p1', name: 'phone', mayApprove: true, version: '0.0', page: 'old'});
    if (at === '/api/live') return new Response(new ReadableStream({start(c) { line = c; tell('state', {sessions: [s, ...W.others || []], computers: [{id: 'c1', name: 'desktop', os: 'linux', online: true, folders: ['/work'], accounts: [account], rights: []}], devices: [], files: [], notes: []}) }}));
    if (/\/state$/.test(at)) return json(W.kept);
    if (/\/events$/.test(at)) { const end = before ? before - 1 : all.length, from = Math.max(0, end - size); return json({first: from + 1, last: end, events: all.slice(from, end), partial: ''}) }
    if (/\/waiting$/.test(at)) return json(W.waits);
    return json({});
  };
  const log = () => document.getElementById('log'), top = e => e.getBoundingClientRect().top;
  // The texts are known by how they begin: what is being written becomes another element when it is a step.
  // With a coordinator the cards of its sessions, and what they ask, are read too.
  const texts = () => [...log().querySelectorAll(':scope > :is(.a, .u, .by:has(> .th), .askq, .told)')].filter(e => e.checkVisibility() && e.textContent), key = e => (e.matches('.a, .u') ? '' : e.matches('.askq') ? 'Asks: ' : e.matches('.told') ? 'Told: ' : 'Card: ') + e.textContent.slice(0, 14);
  const seen = () => { const b = log().getBoundingClientRect(); return texts().map(e => [e, e.getBoundingClientRect()]).filter(([, r]) => r.bottom > b.top + 4 && r.top < b.bottom - 4) };
  // Right before the picture is made, and after what the page itself does then. So it is what somebody sees.
  const frame = () => new Promise(r => requestAnimationFrame(() => { const o = new ResizeObserver(() => { o.disconnect(); if (window.W?.marks) W.look(); r() }); o.observe(document.body) }));
  window.W = {
    posts: [], others: null, waits: {}, seq: all.length, n: 100,
    frame, async frames(n = 3) { for (let i = 0; i < n; i++) await frame() },
    left: () => log().scrollHeight - log().scrollTop - log().clientHeight,
    // up is a person who scrolls. mark is what is in sight then.
    up(px) { log().scrollTop -= px }, end() { log().scrollTop = log().scrollHeight },
    mark() { W.marks = seen().map(([e, r]) => [key(e), r.top]); W.worst = 0; W.which = ''; W.look() },
    look() { for (const [k, was] of W.marks || []) { const e = texts().find(e => key(e) === k), off = e ? Math.abs(top(e) - was) : 999; if (off > W.worst) { W.worst = off; W.which = k + (e ? '' : ' is gone') } } },
    async watch() { while (true) await frame() },
    steps(...list) { on.steps({session: 's1', events: list.map(([kind, more]) => ({seq: ++W.seq, at: Date.now(), kind, ...more}))}) },
    row(more) { Object.assign(s, more); on.session({...state.sessions.find(s => s.id === 's1'), ...more}) }, // a page that connects again gets this too, as from the server
    now(tool, text, more) { const e = {tool, text, from: Date.now()}; return {since: Date.now() - 6e4, ...e, ...more} },
    // what can come in while a session works
    news: {
      text(n = ++W.n) { W.steps(['text', {text: `Answer ${n}. It fits now, and the cart stays as it was. `.repeat(3)}]) },
      remark(n = ++W.n) { W.steps(['text', {text: `Remark ${n}. I go on with it.`}]) },
      step(n = ++W.n) { W.steps(['result', {id: 't' + (n - 1), ok: true, text: 'ok'}], ['tool', {id: 't' + n, tool: 'Read', text: `file-${n}.js`, detail: ''}]); W.row({now: W.now('Read', `file-${n}.js`)}) },
      row() { W.row({updated: Date.now(), now: W.now('Bash', 'npm test')}) },
      writes(n = ++W.n) { on.delta({session: 's1', text: `Words ${n} of what is written now. `.repeat(6)}) },
      request(n = ++W.n) { W.row({prs: [...state.sessions.find(s => s.id === 's1').prs || [], {repo: 'example/shop', number: n, state: 'review', title: 'The button', checks: 'running'}]}) },
      ends() { W.steps(['done', {ms: 9000}]); W.row({state: 'idle', now: undefined}) },
    },
    // The steps that the session keeps: so many, of which the one at this place is busy, and who works under that one.
    list(count, busy, subs = []) {
      const tasks = [...Array(count)].map((_, i) => ({text: `Step ${i + 1}: look at page ${i + 1}`, state: i < busy ? 'done' : i === busy ? 'busy' : 'todo', ...(i === busy && {since: Date.now() - 6e4})}));
      W.row({tasks, list: {id: 5}, now: W.now('Bash', 'npm test', {subs: subs.map((state, i) => ({id: 'b' + i, name: 'Read part ' + i, state, since: Date.now() - 5e3, for: tasks[busy]?.text}))})});
    },
    // Three sessions below a lead: the open one, or one below the open coordinator. Each is at work, but for what is said of it.
    below(...rows) {
      const one = (id, title, parent, more) => ({id, title, parent, state: 'running', computer: 'c1', folder: '/work', account: 'a1', model: 'm1', updated: Date.now(), last: 1, ...more}), boss = state.sessions.find(s => s.id === 's1').role === 'coordinator' ? 'l1' : 's1';
      if (boss === 'l1') on.session(one('l1', 'Lead the shop', 's1', {role: 'manager'}));
      rows.forEach((more, i) => on.session(one('w' + i, `Look at page ${i + 1}`, boss, more)));
    },
    // What a session right below the coordinator does, asks (and which of that is answered), a choice for the user, and a turn on a report that hides itself.
    pr: n => ({repo: 'example/shop', number: n, state: 'review', title: 'The cart', checks: 'running'}),
    kid(i, more) { const id = 'w' + i; on.session({id, title: `Look at page ${i + 1}`, parent: 's1', state: 'running', computer: 'c1', folder: '/work', account: 'a1', model: 'm1', updated: Date.now(), last: 1, ...rowOf(id), ...more}) },
    asks(n, ...done) {
      const all = [...Array(n)].map((_, i) => ({session: 'w' + i % 2, id: 'q' + (i + 1), seq: 30 + i})), was = W.asked ||= new Set;
      W.waits = {...W.waits, replies: true, asks: all.filter((x, i) => !done.includes(i + 1)).map(x => ({session: x.session, way: [x.session], event: {kind: 'ask', id: x.id, seq: x.seq, at: Date.now(), tool: 'Bash', text: 'npm publish', detail: 'command: npm publish\n'.repeat(x.id === 'q2' && W.short ? 1 : 5)}}))};
      for (const [i, x] of all.entries()) for (const how of done.includes(i + 1) ? ['', 'approved'] : ['']) if (!was.has(x.id + how)) { was.add(x.id + how); W.steps(['asked', {...(!how && {text: 'Bash: npm publish'}), asked: {session: x.session, id: x.id, seq: x.seq, ...(how && {how, by: 'phone'})}}]) }
    },
    leaves(how) { const c = W.choice ||= {id: 'z1', question: 'Which colour gets the button? '.repeat(4), options: ['Blue', 'Red'], session: 'w0', at: Date.now(), seq: W.seq + 1}; W.waits = {replies: true, choices: how ? [] : [c]}; W.steps(['choice', {choice: how ? {...c, how: 'taken', why: 'It is blue already.'} : c}]) },
    // The list between two texts, 2 px up from the end, and then more than has room in it: a second question, a choice and one that was missed.
    async listed() { W.waits = {held: []}; W.asks(1); W.steps(['showed', {}]); W.news.text(1); await W.seen(); W.end(); await W.frames(2); W.up(2); await W.frames(2) },
    more() {
      W.kid(2, {state: 'idle'}); W.asks(2); const at = Date.now(); W.choice = {id: 'z1', question: 'Which colour gets the button?', options: ['Blue', 'Red'], session: 'w0', at, seq: W.seq + 1};
      Object.assign(W.waits, {choices: [W.choice], held: [{session: 'w2', way: ['w2'], since: at, mark: 'one', locked: true, missed: [{seq: 40, at, kind: 'ask', id: 'q9', tool: 'Bash', text: 'npm test'}]}]}); W.steps(['choice', {choice: W.choice}]);
    },
    // calm waits until what moved before counts no more, and stops the clock of the page. So what is pressed next comes right
    // after what moves next, however busy this computer is. later lets the clock go on, and waits until that counts no more.
    async calm() { await new Promise(r => setTimeout(r, 700)); const at = performance.now(); performance.now = () => at }, async later() { delete performance.now; await new Promise(r => setTimeout(r, 700)) },
    // question brings one of this thread in the list, which stands above a text.
    async question(id, n) {
      if (!W.waits.replies) { for (const i of [0, 1, 2]) W.kid(i, {}); W.waits = {replies: true, held: [], asks: []}; W.steps(['showed', {}]); W.news.text(1); await W.seen() }
      W.waits.asks = [...W.waits.asks || [], {session: id, way: [id], event: {kind: 'ask', id: 'n' + n, seq: 50 + n, at: Date.now(), tool: 'Bash', text: 'npm publish', detail: 'command: npm publish\n'.repeat(5)}}]; W.steps(['asked', {text: 'Bash: npm publish', asked: {session: id, id: 'n' + n, seq: 50 + n}}]); await W.seen();
    },
    async seen() { lookBelow(); await W.frames(3); while (ses.below.soon || ses.below.got < ses.below.asked) await W.frame(); await W.frames(4) },
    // freed waits until no box keeps an old height and there are this many buttons that answer.
    answers: () => [...log().querySelectorAll(':is(.askq, .wfy, .cq, .told) button:not([data-to])')].filter(e => e.checkVisibility()),
    async freed(n) { const from = Date.now(); while (!ses?.last || ses.fixed.size || W.answers().length < n) { if (Date.now() - from > 3000) throw new Error('it is not freed'); await new Promise(r => requestAnimationFrame(r)) } },
    middle: e => { const r = e.getBoundingClientRect(); return [r.x + r.width / 2, r.y + r.height / 2] },
    // approve is the button of the question of this session, there where it shows.
    approve: i => [...log().querySelectorAll('.askq')].find(e => e.checkVisibility() && e.textContent.includes('Look at page ' + (i + 1)) && e.querySelector('.ops .b'))?.querySelector('.ops .b'),
    hears(n) { W.from = W.seq + 2; W.steps(['user', {id: 'r' + n, from: 'w1', threads: ['w1'], by: 'Workmate', text: 'This comes from Workmate.'}], ['got', {id: 'r' + n, ok: true}]); W.row({state: 'running', now: W.now()}) },
    hides() { W.steps(['tool', {id: 'v1', tool: 'mcp__workmate__nothing_for_user', text: '', detail: 'why: its checks run'}], ['result', {id: 'v1', ok: true, text: 'Noted.'}], ['text', {text: 'HIDDEN. Its checks run now, so there is nothing to do.'}]); const last = W.seq + 1; W.steps(['done', {ms: 9000}], ['quiet', {threads: ['w1'], quiet: {first: W.from, last}}]); W.row({state: 'idle', now: undefined}) },
    // What a lead keeps: what the row says of it, and what the server gives when it is open.
    kept: {n: 3, asked: [1, 2, 3].map(n => ({id: 'm' + n, seq: n, at, text: `Question ${n}. How is the shop today?`})), lines: ['avoid', 'decided', 'decided'].map((part, i) => ({id: 'k' + (3 - i), part, at, text: `Line ${3 - i}. The button is blue.`, why: 'It has to stand out.'}))},
    keeps(row, more) { W.kept = {...W.kept, ...more, n: W.kept.n + 1}; const s = state.sessions.find(s => s.id === 's1'); W.row({keeps: {...s.keeps, ...row, n: W.kept.n}}) },
    line(n = ++W.n) { const lines = [{id: 'k' + n, part: 'decided', at: Date.now(), text: `Line ${n}. The cart keeps its sizes.`, why: 'Asked for.'}, ...W.kept.lines]; W.keeps({decided: lines.length - 1, at: Date.now(), since: Date.now()}, {lines}) },
    blocks: () => [...log().querySelectorAll('.block')].map(e => (e.nextElementSibling ? 'not the last: ' : '') + e.textContent),
  };
}

// ---- The cases ----
// Each gets the page T. still(what) says that nothing in sight moved since the last mark, and
// atEnd(what) that the end is in sight.
class Tab {
  constructor(p, name) { this.p = p; this.name = name; this.wrong = []; this.worst = 0; this.kept = 0; this.hold() }
  do(f, ...x) { return this.p.evaluate(f, x) }
  async rest() { await this.do(() => { W.marks = null; W.end(); return W.frames(3) }) }
  async up(px) { await this.do(([px]) => { W.up(px); return W.frames(2).then(() => W.mark()) }, px) }
  async settle(n = 4) { await this.do(([n]) => W.frames(n), n) }
  async still(what) {
    const [worst, which] = await this.do(() => { W.look(); return [W.worst, W.which] }); this.worst = Math.max(this.worst, worst);
    if (worst > 1) this.wrong.push(`${what}: ${worst === 999 ? which : `“${which}” moves ${Math.round(worst)} px`}`);
    return worst;
  }
  async atEnd(what) { const left = await this.do(() => W.left()); if (Math.abs(left) > 2) { this.kept++; this.wrong.push(`${what}: the end is ${Math.round(left)} px away`) } }
  // hold keeps all pictures back, and shows lets them come: they are there, or have failed, when it is done.
  hold() { this.held ||= new Promise(r => { this.lets = r }) }
  async shows() { this.lets?.(); this.held = null; await this.p.waitForFunction(() => [...document.querySelectorAll('#log img:not([hidden])')].every(e => e.complete)); await this.settle(6) }
  must(ok, what) { if (!ok) this.wrong.push(what) }
}
const UP = [2, 10, 40, 79, 150], comes = (t, what) => t.do(async ([what]) => { W.news[what](); await W.frames(4) }, what);
const opens = async t => { await t.p.locator('.sl').evaluate(e => e.click()); await t.p.locator('#leadin [data-k="i/m1"]').waitFor({state: 'attached'}); await t.settle() }, shuts = async t => { await t.p.locator('.sl').evaluate(e => e.click()); await t.p.locator('#leadin').waitFor({state: 'detached'}); await t.settle() };
const cases = {
  // Before the browser tells of a scroll, and after it.
  ...Object.fromEntries(['text', 'remark', 'step', 'row', 'writes', 'request'].map(what => [`up-${what}`, async t => {
    for (const px of UP) for (const early of [true, false]) {
      await t.rest();
      if (early) await t.do(async ([px, what]) => { W.up(px); W.mark(); W.news[what](); await W.frames(4) }, px, what); else { await t.up(px); await comes(t, what) }
      await t.still(`${px} px up, ${what} ${early ? 'before' : 'after'} the event`);
    }
  }])),
  'up-slowly': async t => { // what is in sight goes down with each tick, and by nothing else
    for (const what of ['text', 'step']) {
      await t.rest(); await t.up(10);
      const off = await t.do(async ([what]) => {
        const log = document.getElementById('log'), box = log.getBoundingClientRect(), e = [...log.querySelectorAll(':scope > .a')].filter(e => e.checkVisibility() && e.getBoundingClientRect().top < box.bottom - 260).at(-1), was = e.getBoundingClientRect().top, wait = ms => new Promise(r => setTimeout(r, ms));
        let stop = false; const news = (async () => { while (!stop) { W.news[what](); await wait(50) } })();
        for (let i = 0; i < 15; i++) { W.up(10); await wait(30) }
        stop = true; await news; await W.frames(3);
        return e.checkVisibility() ? e.getBoundingClientRect().top - was - 150 : 999;
      }, what);
      t.worst = Math.max(t.worst, Math.abs(off)); t.must(Math.abs(off) <= 1, `15 ticks of 10 px with ${what} coming in: ${Math.round(off)} px off`);
    }
  },
  ...Object.fromEntries([10, 150].map(px => [`turn-ends-${px}`, async t => { await t.up(px); await comes(t, 'ends'); await t.do(() => W.frames(20)); await t.still(`${px} px up, the turn ends`) }])),
  'turn-ends-writing': async t => { // what is written now becomes a step
    await t.do(async () => { for (let i = 0; i < 12; i++) { on.delta({session: 's1', text: `Piece ${i} of a long answer, which goes on for a while on this page.\n\n`}); await W.frame() } });
    await t.rest(); await t.up(60); await t.do(async () => { const text = ses.text; W.steps(['text', {text}]); W.news.ends(); await W.frames(20) }); await t.still('60 px up, the answer ends');
  },
  'outside-tool': async t => { // the step, the question and the answer of a service outside Workmate
    for (const px of [10, 150]) {
      await t.rest(); await t.up(px);
      for (const [what, steps, state] of [['its step', [['tool', {id: 'o' + px, tool: 'mcp__workmate__my-notes__search_notes', text: 'order button', detail: '{"query": "order button"}'}]]],
        ['its question', [['ask', {id: 'q' + px, tool: 'my-notes__search_notes', text: 'My notes: Search notes', why: 'My notes is a service outside Workmate. '.repeat(4), detail: 'query: order button'}]], 'asking'],
        ['its answer', [['answer', {id: 'q' + px, ok: true, by: 'phone'}], ['result', {id: 'o' + px, ok: true, text: 'Two notes. '.repeat(40)}]], 'running']]) {
        await t.do(async ([steps, state]) => { W.steps(...steps); if (state) W.row({state}); await W.frames(4) }, steps, state); await t.still(`${px} px up, ${what}`);
      }
    }
  },
  'shorter-asks': async t => { // the question under it becomes one line
    await t.do(async () => { W.steps(['ask', {id: 'q1', tool: 'Bash', text: 'npm publish', detail: 'command: npm publish\n'.repeat(8)}]); W.row({state: 'asking'}); await W.frames(3) });
    for (const px of [10, 150]) { await t.rest(); await t.up(px); await t.do(async ([px]) => { if (px === 10) { W.steps(['answer', {id: 'q1', ok: true, by: 'phone'}]); W.row({state: 'running'}) } else W.news.row(); await W.frames(4) }, px); await t.still(`${px} px up, a question is answered`) }
  },
  'shorter-helpers': async t => {
    const subs = [1, 2, 3, 4].map(n => ({id: 'b' + n, name: 'Read part ' + n, state: 'running', since: Date.now() - 5e3}));
    await t.do(async ([subs]) => { W.row({now: W.now('Agent', 'Read all', {subs})}); await W.frames(3) }, subs);
    await t.rest(); await t.up(10); await t.do(async () => { W.row({now: W.now('Read', 'one.js')}); await W.frames(4) }); await t.still('10 px up, the subagents go');
    await t.do(async ([subs]) => { W.row({now: W.now('Agent', 'Read all', {subs})}); await W.frames(3) }, subs);
    await t.rest(); await t.do(async () => { W.row({now: W.now('Read', 'one.js')}); await W.frames(4) }); await t.atEnd('the subagents go');
  },
  // A turn that runs with the block of steps under it, for who is at the end, and for who reads back.
  ...Object.fromEntries([0, 10, 150].map(px => ['steps-turn-' + (px || 'end'), async t => {
    const all = {
      'the list comes': () => W.list(4, 0), 'a text': () => W.news.text(), 'an action': () => W.news.step(), 'the next step': () => W.list(4, 1), 'subagents come': () => W.list(4, 1, ['running', 'running', 'running']), 'one is done': () => W.list(4, 1, ['done', 'running', 'running']),
      'they are done': () => W.list(4, 1, ['done', 'done', 'done']), 'a remark': () => W.news.remark(), 'a step is added': () => W.list(5, 2), 'the list gets long': () => W.list(9, 3), 'it writes': () => W.news.writes(),
      'it asks': () => { W.steps(['ask', {id: 'q1', tool: 'Bash', text: 'npm publish', detail: 'npm publish'}]); W.row({state: 'asking'}) }, 'it got an answer': () => { W.steps(['answer', {id: 'q1', ok: true, by: 'phone'}]); W.row({state: 'running'}) }, 'the list gets short': () => W.list(2, 1), 'the turn ends': () => W.news.ends(),
    };
    await t.rest(); if (px) await t.up(px);
    for (const [what, f] of Object.entries(all)) {
      await t.do(f); await t.settle(what === 'the turn ends' ? 20 : 4); if (px) await t.still(`${px} px up, ${what}`); else await t.atEnd(what);
      const is = await t.do(() => W.blocks()); t.must(is.length === 1 && !/^not/.test(is[0]), `${what}: ${is.length} blocks ${is}`);
    }
  }])),
  'steps-press': async t => { // what is pressed in the block stays under the finger
    for (const px of [0, 5]) for (const [what, count, busy, subs] of [['3 subagents', 4, 1, ['running', 'running', 'done']], ['4 more', 14, 6, []], ['6 done', 14, 6, []]]) {
      await t.do(([count, busy, subs]) => W.list(count, busy, subs), count, busy, subs); await t.rest(); if (px) await t.up(px); else await t.do(() => W.mark());
      const off = await t.do(async ([what]) => {
        const at = () => document.querySelector('.block .unfold[aria-expanded=true]') || [...document.querySelectorAll('.block .unfold')].find(e => e.textContent.includes(what)), top = () => (what === '4 more' ? document.querySelector('.block') : at()).getBoundingClientRect().top;
        let most = 0; for (let i = 0; i < 2; i++) { const was = top(); at().click(); await W.frames(4); most = Math.max(most, Math.abs(top() - was)) } return most;
      }, what);
      t.worst = Math.max(t.worst, off); t.must(off <= 1, `${px} px up, "${what}" moves ${Math.round(off)} px from under the finger`); await t.still(`${px} px up, "${what}" is pressed`);
    }
    await t.rest(); await comes(t, 'text'); await t.atEnd('after the presses');
  },
  // The next message makes the block one line, above that message, with the step that begins its turn.
  ...Object.fromEntries([0, 10, 150].map(px => ['steps-sent-' + (px || 'end'), async t => {
    await t.do(async () => { W.list(9, 9); W.news.text(); W.news.ends(); await W.frames(20) }); await t.rest(); if (px) await t.up(px);
    const is = async what => { if (px) await t.still(`${px} px up, ${what}`); else await t.atEnd(what) };
    await t.do(async () => { W.steps(['user', {id: 'm300', text: 'Question 300. And the next page?', by: 'phone'}]); await W.frames(4) }); await is('a message is sent');
    const two = await t.do(async () => {
      W.steps(['got', {id: 'm300', ok: true, closes: {id: 5, tasks: state.sessions.find(s => s.id === 's1').tasks}}]); const n = [document.querySelectorAll('.block').length, document.querySelectorAll('.old').length].join(); W.row({state: 'running', list: {id: 5, shut: true}, now: W.now()}); await W.frames(4); return n;
    }); t.must(two === '0,1', `blocks and lines right then: ${two}`); await is('its turn begins');
    await comes(t, 'text'); await is('a text comes'); await t.do(async () => { W.row({list: {id: 5}}); await W.frames(4) }); await is('the same list goes on'); t.must(await t.do(() => W.blocks().length === 1 && !document.querySelector('.old')), 'the block is not back alone');
  }])),
  'steps-old': [async t => { // reading back past those lines, and a press on one
    for (let i = 0; i < 4; i++) for (const early of [true, false]) {
      await t.do(async ([early]) => { const l = document.getElementById('log'); W.marks = null; l.scrollTop = 420; if (!early) await W.frames(1); W.mark(); if (ses.first > 1) await older(); await W.frames(4) }, early); await t.still('reading back');
    }
    const n = await t.do(() => [ses.first, document.querySelectorAll('.old').length].join()); t.must(n === '1,8', `the first step and the number of lines: ${n}`);
    for (const at of [2, 6]) {
      const off = await t.do(async ([at]) => {
        const b = document.querySelectorAll('.old')[at], top = () => b.getBoundingClientRect().top; W.marks = null; b.scrollIntoView({block: 'center'}); await W.frames(3); let most = 0;
        for (let i = 0; i < 2; i++) { const was = top(); b.click(); await W.frames(4); most = Math.max(most, Math.abs(top() - was)) } return most;
      }, at); t.worst = Math.max(t.worst, off); t.must(off <= 1, `the line moves ${Math.round(off)} px from under the finger`);
    }
  }, {talk: [...Array(24)].flatMap((_, i) => turn(i + 1).map(([kind, more]) => [kind, kind === 'user' && i % 3 === 1 ? {...more, closes: {id: i + 1, tasks: [1, 2, 3].map(n => ({text: `Step ${n} of turn ${i}`, state: 'done'}))}} : more])), size: 40}],
  // Pictures come later than the words around them, or not at all.
  'pictures': [async t => {
    for (const [px, what, ...names] of [[10, 'two pictures', '640x480', '480x640'], [0, 'two pictures', '640x480', '1200x200'], [150, 'a small and a tall one', '32x32', '300x1800'], [10, 'one that fails', 'gone'], [0, 'one that fails', 'gone'], [10, 'one that fails beside one that is there', '640x480', 'gone']]) {
      t.hold(); await t.do(async ([names]) => { const n = ++W.n; W.steps(['user', {id: 'p' + n, text: `Picture ${n}. What is this?`, files: names.map(x => ({id: `${x}-${n}`, name: 'cake.png', size: 9000, type: 'image/png'}))}]); W.news.text(); await W.frames(4) }, names);
      await t.rest(); if (px) await t.up(px); else await t.do(() => W.mark()); await t.shows(); await t.still(`${px} px up, ${what} above it`); if (!px) await t.atEnd(what);
    }
  }],
  'pictures-back': [async t => { // reading back past them
    for (let i = 0; i < 3; i++) {
      t.hold(); await t.do(async () => { W.marks = null; document.getElementById('log').scrollTop = 420; await W.frames(2); W.mark(); if (ses.first > 1) await older(); await W.frames(4) }); await t.still('reading back');
      await t.shows(); await t.still('the pictures of the older messages');
    }
    t.must(await t.do(() => document.querySelectorAll('#log .fl').length > 8), 'there are not enough pictures');
  }, {talk: [...Array(24)].flatMap((_, i) => turn(i + 1).map(([kind, more]) => [kind, kind === 'user' ? {...more, files: ['640x480', '480x640', i % 3 ? '800x600' : 'gone'].map(x => ({id: `${x}-${i}`, name: 'cake.png', size: 9000, type: 'image/png'}))} : more])), size: 40}],
  'desktop-picture': async t => { // the first one of the card, and one that fails
    for (const px of [0, 10, 150]) {
      const desk = shot => t.do(async ([shot]) => { state.desktops = shot ? {s1: {state: 'live', shot, now: 'It clicks on Save'}} : {}; drawDesk(); await W.frames(4) }, shot);
      t.hold(); await desk(1); await t.rest(); if (px) await t.up(px); else await t.do(() => W.mark());
      t.must(await t.do(() => !!document.querySelector('.desk img:not([hidden])')), 'the card has no picture'); await t.shows(); await t.still(`${px} px up, the first picture`); if (!px) await t.atEnd('the first picture');
      t.hold(); await desk(9); await t.rest(); if (px) await t.up(px); await t.shows(); if (px) await t.still(`${px} px up, a picture that fails`); else await t.atEnd('a picture that fails'); await desk(0);
    }
  },
  'keyboard': async t => { // it takes 320 px, and gives them back
    const {width, height} = t.p.viewportSize(), high = async h => { await t.p.setViewportSize({width, height: h}); await t.settle() };
    for (const px of [2, 10, 150]) { await t.rest(); await t.up(px); await high(height - 320); await t.still(`${px} px up, the keyboard comes`); await comes(t, 'text'); await high(height); await t.still(`${px} px up, the keyboard goes`) }
    await t.rest(); await high(height - 320); await t.atEnd('the keyboard comes'); await t.do(async () => { W.marks = null; W.up(30); await W.frames(3); W.mark() }); await high(height); await t.still('30 px up while it was there, and it goes');
    await t.rest(); await high(height - 320); await comes(t, 'text'); await high(height); await t.atEnd('the keyboard goes');
  },
  'rotates': async t => { // a phone that is turned, and back: what was read stays in sight, at the same place from the top
    const {width, height} = t.p.viewportSize(), at = () => t.do(() => { const l = document.getElementById('log').getBoundingClientRect(); return [...document.querySelectorAll('#log > .a, #log > .u')].filter(e => e.checkVisibility()).map(e => [e.textContent.slice(0, 14), e.getBoundingClientRect().top - l.top, e.getBoundingClientRect().bottom - l.top, l.height]) });
    for (const px of [700, 2000]) {
      await t.rest(); await t.do(async ([px]) => { W.up(px); await W.frames(2); W.marks = null }, px); // and right after a scroll
      const was = (await at()).filter(([, a, b, h]) => b > 0 && a < h).sort((x, y) => Math.min(y[2], y[3]) - Math.max(y[1], 0) - Math.min(x[2], x[3]) + Math.max(x[1], 0))[0];
      for (const size of [{width: height, height: width}, {width, height}]) { await t.p.setViewportSize(size); await t.p.waitForFunction(w => innerWidth === w, size.width); await t.do(() => W.frames(12)); const [, a, b, h] = (await at()).find(([k]) => k === was[0]) || [0, 9999, 9999, 0]; t.log = [...t.log || [], `${px}: ${was[0]} ${Math.round(was[1])} > ${Math.round(a)}..${Math.round(b)} of ${h}`]; t.must(b > 0 && a < h, `${px} px up, what was read is out of sight: ${Math.round(a)} to ${Math.round(b)} of ${h}`) }
    }
    if (process.env.SAY) console.log(t.log.join('\n'));
  },
  'typing': async t => {
    const box = t.p.getByRole('textbox', {name: 'Message', exact: true});
    for (const px of [10, 0]) {
      await box.fill(''); await t.rest(); if (px) await t.up(px); await box.focus();
      for (let i = 0; i < 6; i++) { await box.pressSequentially('a line'); await t.p.keyboard.press('Shift+Enter'); await comes(t, i % 2 ? 'step' : 'text'); if (!px) await t.atEnd('line ' + i + ' is typed') }
      if (px) await t.still('10 px up, somebody types');
    }
  },
  'end-stays': async t => {
    await t.rest();
    for (const what of ['text', 'step', 'remark', 'writes', 'writes', 'row', 'request', 'text', 'step', 'step', 'ends']) { await comes(t, what); await t.atEnd(what) }
    await t.do(async () => { W.steps(['user', {id: 'm200', text: 'Question 200. One more thing?'}]); W.row({state: 'running', now: W.now()}); W.news.text(); await W.frames(3) }); await t.atEnd('the next turn');
  },
  'end-again': async t => { // who goes back to the end goes along again
    await t.up(150); await comes(t, 'text'); await t.still('150 px up'); await t.do(async () => { W.marks = null; W.end(); await W.frames(2) }); await comes(t, 'text'); await t.atEnd('back at the end');
    await t.do(async () => { W.up(150); await W.frames(2); W.end(); W.up(3); W.end(); W.news.text(); await W.frames(3) }); await t.atEnd('back at the end before the event');
  },
  // What was in sight up there folds a moment later, also while something new comes in. Each is a case of its own, so that the limit of a case is not for the sum of them.
  ...Object.fromEntries(['step', 'text'].flatMap(last => [10, 150].map(px => [`end-again-${last}-${px}`, async t => {
    for (const ms of [0, 60, 140, 200]) {
      await t.up(px); for (const what of ['text', 'step', 'text', 'step', 'text', last]) await comes(t, what);
      await t.do(async ([ms]) => { W.marks = null; W.end(); await new Promise(r => setTimeout(r, ms)); W.news.text(); await W.frames(3) }, ms); await t.atEnd(`back at the end from ${px} px up, a text after ${ms} ms`); await t.do(async () => { await new Promise(r => setTimeout(r, 200)); await W.frames(2) }); await t.atEnd(`and a moment later, ${ms} ms`);
    }
  }]))),
  'end-folds': async t => { // what stood in sight folds right when the box of the message got higher, before the page heard of that
    const box = t.p.getByRole('textbox', {name: 'Message', exact: true});
    for (const last of ['step', 'text']) {
      await box.fill(''); await t.rest(); await t.up(150); for (const what of ['text', 'step', last]) await comes(t, what); await t.rest();
      await box.evaluate(async e => { e.value = 'a line\n'.repeat(5); e.dispatchEvent(new Event('input', {bubbles: true})); tidy('stay'); await W.frames(4) }); await t.atEnd('the box grows while it folds'); await comes(t, 'text'); await t.atEnd('and a text comes');
    }
  },
  'room-goes': async t => { // the room under it is no more than what is needed, and goes when it is out of sight
    await t.do(async () => { W.steps(['ask', {id: 'q1', tool: 'Bash', text: 'npm publish', detail: 'command: npm publish\n'.repeat(8)}]); W.row({state: 'asking'}); await W.frames(3) });
    await t.rest(); await t.up(5); await t.do(async () => { W.steps(['answer', {id: 'q1', ok: true, by: 'phone'}]); W.row({state: 'running'}); await W.frames(4) }); await t.still('5 px up, a question is answered');
    const [room, after] = await t.do(async () => { W.marks = null; const under = () => { const l = document.getElementById('log'), last = [...l.children].filter(e => e.checkVisibility()).at(-1); return l.scrollHeight - l.scrollTop - (last.getBoundingClientRect().bottom - l.getBoundingClientRect().top) }; const room = under(); W.up(600); await W.frames(3); return [room, under()] });
    t.must(room > 60, `there is no room under it: ${Math.round(room)} px`); t.must(after < 40, `${Math.round(after)} px of room stays`);
  },
  'back': async t => { // older steps come in above it
    for (const early of [true, false]) {
      await t.do(async ([early]) => { const l = document.getElementById('log'); l.scrollTop = 420; if (!early) await W.frames(1); W.mark(); const first = ses.first; await older(); await W.frames(4); if (ses.first >= first) throw new Error('nothing older came') }, early);
      await t.still('reading back');
    }
  },
  // The state of a lead stands above the conversation. It takes and gives back room there, for who is at the end and for who reads back.
  ...Object.fromEntries(Object.entries({
    'open': async (t, is) => { for (let i = 0; i < 2; i++) { await opens(t); await is('it opens'); await shuts(t); await is('it closes') } },
    'line': async (t, is) => {
      const line = async what => { const n = await t.do(() => { W.line(); return W.n }); if (what) await t.p.locator(`#leadin [data-k="i/k${n}"]`).waitFor(); await t.settle() };
      await line(); await is('a line comes while it is closed'); await opens(t); await is('it opens'); for (let i = 0; i < 5; i++) { await line(true); await is('a line comes while it is open') }
      await t.do(() => { document.getElementById('leadin').scrollTop = 200 }); await line(true); await is('a line comes while somebody reads in it');
      await comes(t, 'text'); await is('the lead goes on meanwhile', true); await shuts(t); await is('it closes');
    },
    'strike': async (t, is) => {
      const press = async k => { await t.p.locator(`#leadin [data-k="${k}"]`).evaluate(e => e.click()); await t.settle() };
      await opens(t); await press('i/k2'); await is('a line is pressed');
      for (const off of ['phone', '']) {
        await press('strike/k2'); await t.p.locator('#leadin .off').waitFor({state: off ? 'attached' : 'detached'}); await is(off ? 'it is struck out' : 'it counts again');
        await t.do(async ([off]) => { W.steps(['struck', {id: 'k2', ok: !off, by: 'phone', text: 'Line 2. The button is blue.'}]); W.keeps({decided: off ? 1 : 2}, {lines: W.kept.lines.map(x => x.id === 'k2' ? {...x, off} : x)}); await W.frames(6) }, off); await is('the server says so too', true);
      }
      await press('i/k2'); await is('its buttons go'); await shuts(t); await is('it closes');
    },
    // A new lead took over: a line comes in the conversation, and a notice in the state.
    'passed': async (t, is) => {
      for (const open of [false, true]) {
        if (open) { await opens(t); await is('it opens') }
        await t.do(async () => { W.others = [{id: 's2', title: 'Look at the order button (2)', state: 'running', role: 'manager', took: {from: 's1', title: 'Look at the order button', at: Date.now()}, computer: 'c1', folder: '/work', account: 'a1', model: 'm1', updated: 1, last: 1}]; on.session(W.others[0]); W.steps(['passed', {from: 's2', by: 'phone', text: 'Look at the order button (2)', at: Date.now()}]); W.row({next: 's2'}); await W.frames(4) });
        if (open) await t.p.locator('#leadin .sbox.calm').waitFor(); await t.settle(); await is(`another lead took over, ${open ? 'open' : 'closed'}`, true);
        await t.do(async () => { W.row({next: undefined}); await W.frames(4) }); await t.settle(); await is('as before');
      }
      await shuts(t); await is('it closes');
    },
    // Each notice comes and goes, while it is closed and while it is open.
    ...Object.fromEntries([['held', {held: 1}, {held: 0}, 'not saved'], ['late', {since: 1}, {since: 0}, 'out of date']].map(([name, on, off, says]) => [name, async (t, is) => {
      const bad = t.p.locator('.sl .bad', {hasText: says}), box = t.p.locator('#leadin .sbox');
      for (const open of [false, true]) {
        if (open) { await opens(t); await is('it opens') }
        await t.do(([r]) => { W.keeps('since' in r ? {since: Date.now() - 46 * 6e4} : r) }, on); await bad.waitFor(); if (open) await box.waitFor(); await t.settle(); await is(`${says} comes, ${open ? 'open' : 'closed'}`);
        await t.do(([r]) => { W.keeps('since' in r ? {since: Date.now()} : r) }, off); await bad.waitFor({state: 'detached'}); if (open) await box.waitFor({state: 'detached'}); await t.settle(); await is(`${says} goes, ${open ? 'open' : 'closed'}`);
      }
      // The page has just heard the server then. Else it connects again, and that draws the notice too.
      if (name === 'late') { await t.do(() => { const now = Date.now; Date.now = () => now() + 46 * 6e4; hears() }); await box.waitFor(); await t.settle(); await is('it gets out of date by itself') }
      await shuts(t); await is('it closes');
    }])),
  }).map(([name, act]) => ['lead-state-' + name, [async t => {
    for (const px of [0, 10, 150, 700]) { await t.rest(); if (px) await t.up(px); else await t.do(() => W.mark()); await act(t, async (what, came) => { if (!px) await t.atEnd(what); if (came && !px) await t.do(() => W.mark()); else await t.still(`${px} px up, ${what}`) }) }
  }, {row: {role: 'manager', keeps: {n: 3, at: Date.now(), since: Date.now(), decided: 2, avoid: 1}}}]])),
  'stop-below': [async t => { // the button that a lead at rest gets, and what it asks
    const below = state => t.do(async ([state]) => { W.others = [{id: 's2', title: 'Look at the cart', state, parent: 's1', computer: 'c1', folder: '/work', account: 'a1', model: 'm1', updated: 1, last: 1}]; on.session(W.others[0]); await W.frames(4) }, state);
    for (const px of [2, 40, 150]) {
      await below('idle'); await t.rest(); await t.up(px); await below('running'); await t.still(`${px} px up, a session below begins`);
      await t.p.getByRole('button', {name: 'Stop', exact: true}).click(); await t.p.locator('dialog[open] h2', {hasText: 'Stop the session below too?'}).waitFor(); await t.settle(); await t.still(`${px} px up, it asks`);
      await comes(t, 'row'); await t.p.keyboard.press('Escape'); await t.p.locator('dialog[open]').waitFor({state: 'detached'}); await t.settle(); await t.still(`${px} px up, the question goes`);
      await below('idle'); await t.still(`${px} px up, it ended`);
    }
    await t.rest(); await below('running'); await t.atEnd('a session below begins');
  }, {row: {role: 'manager', state: 'idle', now: undefined}}],
  // The line of the sessions below a lead opens when one needs help and folds when it does not, and so does the box with the coordinator.
  ...Object.fromEntries([0, 2, 10, 150].flatMap(px => [['under', {role: 'manager'}], ['under-rests', {role: 'manager', state: 'idle', now: undefined}], ['help-box', {role: 'coordinator'}]].map(([name, row]) => [`${name}-${px || 'end'}`, [async t => {
    const box = name === 'help-box', shows = () => t.do(() => document.querySelectorAll('.team .s').length), all = {
      'they begin': [() => { if (rowOf('s1').role === 'manager') W.list(4, 1); W.below({}, {}, {}) }, 0], 'one asks': [() => W.below({}, {state: 'asking'}, {}), box ? 0 : 1], 'one stops': [() => W.below({state: 'failed'}, {state: 'asking'}, {}), box ? 1 : 2], 'a text': [() => W.news.text(), box ? 1 : 2],
      'a third one': [() => W.below({state: 'failed'}, {state: 'failed'}, {state: 'idle', prs: [{repo: 'example/shop', number: 7, state: 'review', title: 'The cart', checks: 'failed'}]}), 3], 'an action': [() => W.news.step(), 3],
      'one is helped': [() => W.below({}, {state: 'failed'}, {}), 1], 'all are helped': [() => W.below({}, {}, {}), 0], 'a remark': [() => W.news.remark(), 0], 'one stops again': [() => W.below({state: 'failed'}, {}, {}), 1], 'the turn ends': [() => W.news.ends(), 1], 'that is helped too': [() => W.below({}, {}, {}), 0],
    };
    await t.rest(); if (px) await t.up(px);
    for (const [what, [f, n]] of Object.entries(all)) {
      if (what === 'one is helped') { await t.rest(); if (px) await t.up(px) } // with all of it open, so that it gets shorter right under who reads
      await t.do(f); await t.settle(what === 'the turn ends' ? 20 : 4); if (px) await t.still(`${px} px up, ${what}`); else await t.atEnd(what); const now = await shows(); t.must(now === n, `${what}: ${now} sessions show, not ${n}`);
    }
  }, {row}]]))),
  'under-press': [async t => { // what is pressed stays under the finger, and so does the text
    for (const px of [0, 5]) for (const help of [false, true]) {
      await t.do(async ([help]) => { W.list(4, 1); W.below(help ? {state: 'failed'} : {}, {}, {}); await W.frames(3) }, help); await t.rest(); if (px) await t.up(px); else await t.do(() => W.mark());
      const off = await t.do(async () => { const b = document.querySelector('.block [data-k=team]'), top = () => b.getBoundingClientRect().top; let most = 0; for (let i = 0; i < 2; i++) { const was = top(); b.click(); await W.frames(4); most = Math.max(most, Math.abs(top() - was)) } return most });
      t.worst = Math.max(t.worst, off); t.must(off <= 1, `${px} px up, the line moves ${Math.round(off)} px from under the finger`); await t.still(`${px} px up, the line is pressed`);
    }
  }, {row: {role: 'manager'}}],
  // A turn of a coordinator that ends: its steps go into one line, and what is in sight then waits with that.
  ...Object.fromEntries(['', 'box', 'cards'].flatMap(kind => [0, 2, 40, 150, 300].map(px => [`boss-ends${kind && '-' + kind}-${px || 'end'}`, [async t => {
    if (kind === 'cards') await t.do(() => { W.below({}, {}); on.session({...rowOf('w0'), parent: 's1'}); on.session({...rowOf('w1'), parent: 's1'}) }); else if (kind) await t.do(() => W.below({state: 'failed'}, {}, {})); await t.rest(); if (px) await t.up(px);
    const is = async what => { if (px) await t.still(`${px} px up, ${what}`); else await t.atEnd(what) };
    await comes(t, 'ends'); await t.do(() => W.frames(20)); await is('the turn ends');
    for (const n of [101, 102]) { await t.do(async ([n]) => { W.steps(['user', {id: 'm' + n, from: 'w1', threads: ['w1', 'w0'], by: 'Workmate', text: 'This comes from Workmate.'}], ['got', {id: 'm' + n, ok: true}]); W.row({state: 'running', now: W.now()}); W.news.step(); W.news.step(); await W.frames(3); W.news.text(); W.news.ends(); await W.frames(20) }, n); await is('and turn ' + n + ' about its threads') }
    if (!px) return;
    // Once it is out of sight it is one line, as always.
    const left = await t.do(async () => { W.marks = null; W.up(1500); await new Promise(r => setTimeout(r, 250)); await W.frames(3); W.end(); await new Promise(r => setTimeout(r, 250)); await W.frames(3); return [...document.querySelectorAll('#log > :is(.run, .ln, .by:has(> .th))')].filter(e => e.checkVisibility()).length }); t.must(!left, `${left} steps stay beside the line of their turn`); await t.atEnd('back at the end');
  }, {row: {role: 'coordinator'}, talk: kind === 'cards' ? [...talk, ...leads] : undefined}]]))),
  // What only a coordinator has, with words of it above and under that: a card of a session, a question of one, the
  // list of what waits, a choice, a reply that goes and is answered, and a turn that hides itself.
  ...Object.fromEntries(Object.entries({
    card: [[], ['it asks', () => W.kid(0, {state: 'asking'})], ['it goes on', () => W.kid(0, {state: 'running'})], ['it gets a pull request', () => W.kid(0, {prs: [W.pr(7)]})], ['and one more', () => W.kid(0, {prs: [W.pr(7), W.pr(8)]})], ['it ends', () => W.kid(0, {state: 'idle'})], ['the other one stops', () => W.kid(1, {state: 'failed'})], ['one more starts', () => { on.session({...rowOf('w1'), id: 'w2'}); W.steps(['tool', {id: 'k1', tool: 'mcp__workmate__start_session', text: 'a title'}], ['result', {id: 'k1', ok: true, text: 'Started as w2. You get a message when it is finished, so do not wait or look for it in this turn.'}]) }], ['a text', () => W.news.text()], ['the turn ends', () => W.news.ends()]],
    ask: [[() => W.asks(1), () => W.news.text(1)], ['another asks', () => W.asks(2)], ['a text', () => W.news.text()], ['the first is answered', () => W.asks(2, 1)], ['the other too', () => W.asks(3, 1, 2)], ['the turn ends', () => W.news.ends()]],
    list: [[() => { W.waits = {held: []}; return W.asks(1) }, () => W.steps(['showed', {}]), () => W.news.text(1)], ['another asks', () => W.asks(2)], ['a text', () => W.news.text()], ['the first is answered', () => W.asks(2, 1)], ['the other too', () => W.asks(3, 1, 2)], ['the next list', () => W.steps(['showed', {}])], ['the turn ends', () => W.news.ends()]],
    choice: [[() => W.leaves(), () => W.news.text(1)], ['a text', () => W.news.text()], ['the turn ends', () => W.news.ends()], ['it is answered', () => W.leaves(true)]],
    reply: [[() => W.steps(['told', {text: 'And the cart?', told: {session: 'w0', seq: 9}}]), () => W.news.text(1)], ['its thread is at work', () => W.kid(0, {state: 'running', now: {since: Date.now() - 6e4}, unread: [{seq: 9, back: true}]})], ['it is asked something', () => W.kid(0, {state: 'asking'})], ['the thread read it', () => W.kid(0, {state: 'running', unread: []})], ['it answers', () => W.steps(['told', {text: 'The cart is fine. '.repeat(20), told: {session: 'w0', seq: 9, end: 18, how: 'done', says: 'all'}}])], ['a text', () => W.news.text()], ['the turn ends', () => W.news.ends()]],
    calm: [[() => W.news.ends()], ['a report comes', () => W.hears(1)], ['its turn hides itself', () => W.hides()], ['a report again', () => W.hears(2)], ['a step breaks', () => W.steps(['tool', {id: 'k9', tool: 'Bash', text: 'npm test'}], ['result', {id: 'k9', ok: false, text: 'it failed'}])], ['that turn shows', () => { W.news.text(); W.news.ends() }]],
  }).flatMap(([kind, [first, ...then]]) => [0, 2, 40, 150, 300].map(px => [`boss-${kind}-${px || 'end'}`, [async t => {
    const does = async f => { await t.do(f); await t.do(async () => { lookBelow(); await W.frames(3); while (ses.below.soon || ses.below.got < ses.below.asked) await W.frame(); await W.frames(4) }) };
    await t.do(() => { W.kid(0, {}); W.kid(1, {}) }); for (const f of first) await does(f);
    await t.rest(); const still = px || kind === 'ask'; if (px) await t.up(px); else if (still) await t.do(() => W.mark()); // with its buttons in sight nobody goes along
    for (const [what, f] of then) { await does(f); if (still) await t.still(`${px} px up, ${what}`); else await t.atEnd(what) }
    // Once that is out of sight, all of it has its own height again.
    const left = await t.do(async () => { W.marks = null; W.up(3000); await new Promise(r => setTimeout(r, 250)); await W.frames(3); return document.querySelectorAll('#log > .fixed').length }); t.must(!left, `${left} boxes keep an old height`);
  }, {row: {role: 'coordinator'}, talk: [...talk, ...leads]}]]))),
  // A box that kept its height gets another one, and its buttons go to another place. A press right after that was meant
  // for what stood there, so it does nothing: in each way that it is freed, for each button in it. And a moment later they work.
  ...Object.fromEntries(Object.entries({
    end: () => W.end(), row: () => { W.end(); W.kid(0, {updated: Date.now()}) }, text: () => { W.end(); W.news.text() }, link: () => { W.end(); on.state({...state}) }, away: () => W.up(3000),
    press: () => W.approve(0).click(), other: async () => { go('s/w1'); await W.frames(4); go('s/s1') }, turned: null,
  }).map(([way, f]) => [`held-${way}`, [async t => {
    await t.do(async () => { W.kid(0, {}); W.kid(1, {}); await W.listed(); W.more(); await W.seen(); await W.calm(); W.others = state.sessions.filter(s => s.id !== 's1') }); t.must(await t.do(() => ses.fixed.size > 0), 'no box keeps its height');
    const back = way === 'other'; // then the steps of the server come again, and those have no list
    await t.do(([n]) => { W.posts = []; W.after = W.freed(0).then(() => W.freed(n)).then(() => { const all = W.answers(); all.forEach(b => b.click()); return all.map(b => b.textContent) }); W.after.catch(() => {}) }, back ? 4 : 7);
    if (f) await t.do(f); else await t.p.setViewportSize({width: 800, height: 390});
    const keys = await t.do(() => W.after), said = keys.join(', '); for (const k of back ? ['Approve', 'Refuse'] : ['Approve', 'Refuse', 'Blue', 'Something else…', 'Answer', 'Ask again', 'Reply']) t.must(said.includes(k), `there is no ${k} in ${said}`);
    await t.settle(6); const did = await t.do(() => [...W.posts, ses.reply && 'a reply opens', ses.below.open && 'the tray opens', document.activeElement.matches('.cmp textarea') && 'own words'].filter(Boolean).join()), mine = way === 'press' ? 'w0/answer' : '';
    t.must(did === mine, `right after that these did something: ${did}`);
    await t.do(async () => { await W.later(); W.posts = []; W.approve(1)?.click(); await W.frames(3) }); t.must(await t.do(() => W.posts[0]) === 'w1/answer', 'a moment later the button does nothing');
  }, {row: {role: 'coordinator'}, talk: [...talk, ...leads]}]])),
  // The same with a real mouse, and with a finger: one press for the first question, 60 ms after the second one took its place,
  // and two presses in the room of a question that somebody answered elsewhere.
  ...Object.fromEntries(['mouse', 'touch'].map(by => [`held-by-${by}`, [async t => {
    const press = (x, y) => by === 'touch' ? t.p.touchscreen.tap(x, y) : t.p.mouse.click(x, y), none = async what => { await t.settle(6); const did = await t.do(() => W.posts.join()); t.must(!did, `${what}: ${did}`) };
    await t.do(async () => { W.kid(0, {}); W.kid(1, {}); await W.listed(); W.asks(2); await W.seen(); await W.calm(); W.posts = [] });
    const [was, now] = await t.do(async () => { W.end(); await W.frame(); const was = W.middle(W.approve(0)); W.kid(0, {updated: Date.now()}); await W.freed(4); await new Promise(r => setTimeout(r, 60)); return [was, W.middle(W.approve(1))] });
    await press(...was); await press(...now); await none('a press right after the list got longer');
  }, {row: {role: 'coordinator'}, talk: [...talk, ...leads], touch: by === 'touch'}]])),
  // A press that goes wrong, at once or a moment later: the words about it are in sight, the button stays where it is once they
  // are, and it can be pressed again. At the end, and for who reads back. On a phone a choice is first scrolled into sight.
  ...Object.fromEntries([['Ask again', 0], ['Ask again', 40], ['Blue', 0], ['Blue', 40]].flatMap(([name, px]) => [1, 80].map(ms => [`held-wrong-${name === 'Blue' ? 'choice-' : ''}${ms > 1 ? 'late' : 'now'}-${px || 'end'}`, [async t => {
    await t.do(async ([ms]) => { W.kid(0, {}); W.kid(1, {}); W.more(); W.waits = {...W.waits, asks: []}; W.steps(['showed', {}]); W.news.text(1); await W.seen(); W.breaks = ms }, ms); await t.rest(); if (px) await t.up(px);
    const it = f => t.do(`(${f})(W.answers().find(b => b.closest('.wfy') && b.textContent.includes('${name}')))`);
    // came is where the button is at the moment that the words come, before the page does anything else.
    await t.do(([name]) => { let gone = true; new MutationObserver(() => { if (!document.querySelector('#log .wfy [role=alert]')) gone = true; else if (gone) { gone = false; W.came = W.answers().find(b => b.closest('.wfy') && b.textContent.includes(name)).getBoundingClientRect().y } }).observe(document.getElementById('log'), {childList: true, subtree: true}) }, name);
    const press = async () => { await t.do(() => { W.came = null }); await it(b => { const {top, bottom} = document.getElementById('log').getBoundingClientRect(), r = b.getBoundingClientRect(); if (r.top < top || r.bottom > bottom) b.scrollIntoView({block: 'center'}) }); await t.p.waitForTimeout(700); const [x, y] = await it(b => W.middle(b)); await t.p.mouse.click(x, y) };
    const at = () => it(b => { const a = document.querySelector('#log .wfy [role=alert]'), box = b.closest('.wfy').getBoundingClientRect(); return {by: Math.round(b.getBoundingClientRect().y - W.came), cut: a.getBoundingClientRect().bottom > box.bottom + 1, dead: !!b.closest('[inert]')} });
    for (const n of [1, 2]) {
      await press(); await t.p.waitForFunction(n => W.posts.length === n && W.came !== null, n).catch(() => { throw new Error(`press ${n} does nothing`) });
      await t.do(() => W.seen()); const now = await at(); t.must(!now.cut, `press ${n}: nobody sees that it went wrong`); t.must(!now.dead, `press ${n}: the button is out of reach`); t.must(Math.abs(now.by) <= 1, `press ${n}: the button moves ${now.by} px after the words came`);
    }
  }, {row: {role: 'coordinator'}, talk: [...talk, ...leads]}]]))),
  // The same for who scrolls before the answer is there: the words are not cut off. The list gets higher between two texts
  // then, so only the one that takes most of the screen stays.
  'held-wrong-scrolled': [async t => {
    await t.do(async () => { await W.question('w0', 1); W.waits.asks = []; W.waits.held = [{session: 'w2', way: ['w2'], since: Date.now(), mark: 'one', missed: [{seq: 40, at: Date.now(), kind: 'ask', id: 'q9', tool: 'Bash', text: 'npm test'}]}]; W.kid(2, {state: 'idle'}); await W.seen(); W.breaks = 400 }); await t.rest(); await t.up(20); await t.p.waitForTimeout(700);
    await t.p.mouse.click(...await t.do(() => W.middle(W.answers().find(b => b.textContent === 'Ask again')))); await t.p.waitForFunction(() => W.posts.length === 1); await t.do(() => W.frames(3)); await t.up(10);
    const most = () => t.do(() => { const log = document.getElementById('log').getBoundingClientRect(), high = e => { const r = e.getBoundingClientRect(); return Math.min(r.bottom, log.bottom) - Math.max(r.top, log.top) }; W.most ||= [...document.querySelectorAll('#log > :is(.a, .u)')].filter(e => e.checkVisibility()).sort((a, b) => high(b) - high(a))[0]; return W.most.getBoundingClientRect().top }), was = await most();
    await t.p.waitForFunction(() => document.querySelector('#log .wfy [role=alert]')); await t.do(() => W.seen()); const by = await most() - was; t.must(Math.abs(by) <= 1, `what they read moves ${Math.round(by)} px`);
    t.must(await t.do(() => { const d = document.querySelector('#log > .wfy'); return !d.querySelector('[inert]') && d.querySelector('[role=alert]').getBoundingClientRect().bottom <= d.getBoundingClientRect().bottom + 1 }), 'nobody sees that it went wrong');
  }, {row: {role: 'coordinator'}, talk: [...talk, ...leads]}],
  // What a person asks for with a press in the list comes there a second later, and shows whole: the question of a thread that
  // may ask again, the next one after a yes, and the next choice after an answer. All above the list stays, and only for what
  // has no room under it all goes up, no further than that needs.
  ...Object.fromEntries(['ask', 'approve', 'choice', 'ask-tall'].flatMap(what => [0, 40].map(px => [`held-asked-${what}-${px || 'end'}`, [async t => {
    const tall = what === 'ask-tall', kind = tall ? 'ask' : what;
    await t.do(async ([kind, tall]) => {
      const at = Date.now(), one = (session, id, seq) => ({session, way: [session], event: {kind: 'ask', id, seq, at, tool: 'Bash', text: 'npm publish', detail: 'command: npm publish\n'.repeat(tall ? 5 : 1)}}), choice = (id, more) => ({id, question: 'Which colour gets the button?', options: ['Blue', 'Red'], session: 'w0', at, seq: W.seq + 1, ...more});
      W.kid(0, {}); W.kid(1, {}); W.kid(2, {state: 'idle'}); const first = {ask: {held: [{session: 'w2', way: ['w2'], since: at, mark: 'one', missed: [{seq: 40, at, kind: 'ask', id: 'q9', tool: 'Bash', text: 'npm test'}]}]}, approve: {asks: [one('w2', 'n1', 41)]}, choice: {choices: [choice('z1')]}}[kind];
      W.waits = {replies: true, held: [], ...first}; if (kind === 'choice') W.steps(['choice', {choice: first.choices[0]}]); W.steps(['showed', {}]); W.news.text(1); await W.seen(); W.end(); await W.seen();
      W.next = async () => {
        W.waits = {replies: true, held: []}; await W.seen(); await new Promise(r => setTimeout(r, 1000));
        if (kind === 'choice') { const c = choice('z2', {question: 'And which colour gets the bar at the top of the page?'}); W.waits.choices = [c]; W.steps(['choice', {choice: c}]) } else { W.waits.asks = [one('w2', 'n2', 45)]; W.steps(['asked', {text: 'Bash: npm publish', asked: {session: 'w2', id: 'n2', seq: 45}}]) }
        await W.seen();
      };
    }, kind, tall); if (px) await t.up(px); await t.p.waitForTimeout(700);
    const name = {ask: 'Ask again', approve: 'Approve', choice: 'Blue'}[kind], again = kind === 'choice' ? 'Blue' : 'Approve', middle = name => t.do(([name]) => W.middle(W.answers().find(b => b.closest('.wfy') && b.textContent.includes(name) && !b.disabled)), name);
    const above = () => t.do(() => { let e = document.querySelector('#log > .wfy').previousElementSibling; while (!e.matches('.a, .u') || !e.checkVisibility()) e = e.previousElementSibling; return e.getBoundingClientRect().bottom });
    const was = await above(); await t.p.mouse.click(...await middle(name)); await t.p.waitForFunction(() => W.posts.length === 1); await t.do(() => W.next()); const by = await above() - was;
    const sees = await t.do(([again]) => { const b = W.answers().find(b => b.closest('.wfy') && b.textContent.includes(again) && !b.disabled), row = b?.closest('.wfy > div > *').getBoundingClientRect(), box = b?.closest('.wfy').getBoundingClientRect(), log = document.getElementById('log').getBoundingClientRect(); return b && {dead: !!b.closest('[inert]'), cut: Math.round(row.bottom - box.bottom), out: Math.round(Math.max(row.bottom - log.bottom, log.top - row.top)), high: Math.round(row.height), log: Math.round(log.height)} }, again);
    t.must(sees && !sees.dead && sees.cut <= 1 && sees.out <= 1, `it does not show whole: ${JSON.stringify(sees)}`); t.must(Math.abs(by) <= 1 || (tall || kind === 'choice') && by < 0 && Math.abs(sees.out + 6) <= 1, `what stands above it moves ${Math.round(by)} px, ${JSON.stringify(sees)}`);
    await t.p.waitForTimeout(600); await t.p.mouse.click(...await middle(again)); await t.settle(6); t.must(await t.do(() => W.posts.length) === 2, 'it cannot be answered');
  }, {row: {role: 'coordinator'}, talk: [...talk, ...leads]}]]))),
  // After such a press the question of another thread is still held. Who scrolled since reads something else, so then it holds
  // for the thread that they pressed for too, and what they read stays.
  'held-asked-other': [async t => {
    await t.do(async () => {
      const at = Date.now(); W.kid(0, {}); W.kid(1, {}); W.kid(2, {state: 'idle'}); W.waits = {replies: true, held: [{session: 'w2', way: ['w2'], since: at, mark: 'one', missed: [{seq: 40, at, kind: 'ask', id: 'q9', tool: 'Bash', text: 'npm test'}]}]};
      W.steps(['showed', {}]); W.news.text(1); await W.seen(); W.end(); await W.seen(); W.comes = async id => { const n = +id.slice(1); W.waits = {replies: true, held: [], asks: [...W.waits.asks || [], {session: id, way: [id], event: {kind: 'ask', id: 'n' + n, seq: 50 + n, at, tool: 'Bash', text: 'npm publish', detail: 'command: npm publish\n'.repeat(5)}}]}; W.steps(['asked', {text: 'Bash: npm publish', asked: {session: id, id: 'n' + n, seq: 50 + n}}]); await W.seen() };
    });
    const held = () => t.do(() => !!document.querySelector('#log > .wfy.fixed'));
    await t.up(40); await t.p.waitForTimeout(700); await t.p.mouse.click(...await t.do(() => W.middle(W.answers().find(b => b.textContent === 'Ask again')))); await t.p.waitForFunction(() => W.posts.length === 1); await t.do(async () => { W.waits.held = []; await W.seen(); W.mark() });
    await t.do(() => W.comes('w1')); await t.still('another thread asks'); t.must(await held(), 'the list does not keep its height for another thread');
    await t.do(async () => { W.news.text(); W.news.text(); await W.frames(3) }); await t.still('the coordinator writes'); await t.up(20); await t.do(() => W.comes('w2')); await t.still('who scrolled since gets the question'); t.must(await held(), 'the list does not keep its height for who scrolled');
  }, {row: {role: 'coordinator'}, talk: [...talk, ...leads]}],
  // Who pressed Approve and reads on: two texts come under the list, and they scroll up to those, with the list partly in sight.
  ...Object.fromEntries([3, 30, 60].map(px => [`held-asked-scrolled-${px}`, [async t => {
    await t.do(() => W.question('w2', 1)); await t.p.waitForTimeout(700); await t.p.mouse.click(...await t.do(() => W.middle(W.approve(2)))); await t.p.waitForFunction(() => W.posts.length === 1); await t.do(async () => { W.waits.asks = []; await W.seen(); W.news.text(); W.news.text(); await W.frames(4) });
    await t.up(px); t.must(await t.do(() => document.querySelector('#log > .wfy').getBoundingClientRect().bottom > document.getElementById('log').getBoundingClientRect().top), 'the list is out of sight'); await t.do(() => W.question('w2', 2)); await t.still(`${px} px up, the next question`);
    t.must(await t.do(() => /1 waits for you/.test(ses.below.bar.textContent) && !ses.below.bar.hidden), 'the bar does not tell of it');
  }, {row: {role: 'coordinator'}, talk: [...talk, ...leads]}]])),
  // One press asks for one thing: the question after that, with the first one still open, is held like any other.
  'held-asked-twice': [async t => {
    await t.do(() => W.question('w2', 1)); await t.up(20); await t.p.waitForTimeout(700); await t.p.mouse.click(...await t.do(() => W.middle(W.approve(2)))); await t.p.waitForFunction(() => W.posts.length === 1); await t.do(async () => { W.waits.asks = []; await W.seen() });
    await t.do(() => W.question('w2', 2)); t.must(await t.do(() => !document.querySelector('#log > .wfy.fixed') && !!W.approve(2)), 'the first one does not show'); await t.do(() => W.mark()); const top = () => t.do(() => document.querySelector('#log > .wfy').getBoundingClientRect().top), was = await top();
    await t.do(() => W.question('w2', 3)); const by = await top() - was; await t.still('the second question'); t.must(Math.abs(by) <= 1, `the list moves ${Math.round(by)} px`); t.must(await t.do(() => !!document.querySelector('#log > .wfy.fixed')), 'the list does not keep its height');
  }, {row: {role: 'coordinator'}, talk: [...talk, ...leads]}],
  // At the end the list is only held on to until a newer text stands under it, or until a press in the tray or the message box.
  ...Object.fromEntries(['text', 'tray', 'box'].map(what => [`held-asked-end-${what}`, [async t => {
    await t.do(async () => { await W.question('w0', 1); await W.question('w1', 2); W.end(); await W.frames(3) }); await t.p.waitForTimeout(700); await t.do(() => W.approve(0).click()); await t.p.waitForFunction(() => W.posts.length === 1); await t.do(async () => { W.waits.asks.shift(); await W.seen() });
    if (what !== 'box') await t.do(async () => { W.news.remark(); W.news.remark(); await W.frames(4); W.end(); await W.frames(3) });
    const newest = () => t.do(() => [...document.querySelectorAll('#log > .a')].filter(e => e.checkVisibility()).at(-1).getBoundingClientRect().top), was = await newest();
    if (what === 'box') await t.p.locator('.cmp textarea').click();
    if (what === 'tray') { await t.p.locator('.now.below').click(); await t.p.waitForTimeout(700); await t.p.locator('#tray').getByRole('button', {name: 'Approve'}).click(); await t.p.waitForFunction(() => W.posts.length === 2) }
    await t.do(async () => { W.waits.asks = []; await W.seen(); await W.frames(4) }); const by = await newest() - was, room = await t.do(() => ses.room); t.must(by >= -1, `the newest text jumps up ${Math.round(-by)} px, with ${room} px of empty room under it`);
  }, {row: {role: 'coordinator'}, talk: [...talk, ...leads]}]])),
  // What does not fit in a box that kept its height is out of reach too: for Tab and Enter, and for who hears the page.
  'held-keys': [async t => {
    await t.do(async () => { W.kid(0, {}); W.kid(1, {}); await W.listed(); W.more(); await W.seen(); await W.calm(); W.posts = []; W.approve(0).focus() }); const seen = [];
    const open = await t.do(() => { const d = document.querySelector('#log > .wfy.fixed'); return [...d.querySelectorAll('button')].filter(e => e.getBoundingClientRect().bottom > d.getBoundingClientRect().bottom + 1 && !e.closest('[inert]')).map(e => e.textContent).join() }); t.must(!open, `cut off, and still there for who hears the page: ${open}`);
    if (t.p.context().browser().browserType().name() === 'chromium') { // that one tells what a screen reader gets
      const all = (await (await t.p.context().newCDPSession(t.p)).send('Accessibility.getFullAXTree')).nodes.filter(n => !n.ignored && n.role?.value === 'button').map(n => n.name?.value); t.must(all.filter(n => n === 'Approve').length === 1 && !all.some(n => /^(Ask again|Blue)$/.test(n)), `a screen reader meets ${all.join()}`);
    }
    for (let i = 0; i < 14; i++) {
      await t.p.keyboard.press('Tab');
      const [name, cut] = await t.do(() => { const e = document.activeElement, box = e.closest('#log > .fixed'); return [e.textContent.slice(0, 20), !!box && e.getBoundingClientRect().bottom > box.getBoundingClientRect().bottom + 1] });
      seen.push(name); if (!cut) continue; t.must(false, `Tab goes to ${name}, which nobody sees`); if (name === 'Approve') await t.p.keyboard.press('Enter'); await t.settle();
    }
    t.must(seen.includes('Refuse'), `Tab does not go to what is in sight: ${seen.join()}`); const did = await t.do(() => W.posts.join()); t.must(!did, `the keyboard did ${did}`);
    // Free again all of it is there.
    await t.do(async () => { W.end(); await W.freed(7); await W.later() }); t.must(await t.do(() => !document.querySelector('#log [inert]')), 'something stays out of reach'); await t.do(() => W.approve(1).focus()); await t.p.keyboard.press('Enter'); await t.settle(); t.must(await t.do(() => W.posts.join()) === 'w1/answer', 'the second question cannot be answered later');
  }, {row: {role: 'coordinator'}, talk: [...talk, ...leads]}],
  // A question of the coordinator itself stands under such a box, and moves with it.
  'held-own': [async t => {
    const press = () => t.do(() => { [...document.querySelectorAll('#log > .ask .b')].find(b => b.textContent === 'Approve').dispatchEvent(new MouseEvent('click', {bubbles: true, cancelable: true, detail: 1})); return W.frames(3).then(() => W.posts.join()) }), at = () => t.do(() => document.querySelector('#log > .ask').getBoundingClientRect().top);
    await t.do(async () => { W.kid(0, {}); W.kid(1, {}); await W.listed(); W.asks(2); await W.seen(); W.steps(['ask', {id: 'q0', tool: 'Bash', text: 'npm run release', detail: 'command: npm run release'}]); W.row({state: 'asking'}); await W.frames(3); W.up(6 - W.left()); await W.calm(); W.posts = [] });
    const was = await at(); await t.do(async () => { movedAt.log = performance.now(); W.approve(0).click(); await W.freed(4) }); const by = await at() - was; // a press in the list that comes too soon frees it, and does nothing else
    t.must(Math.abs(by) > 20, `it moved only ${by} px`); const did = await press(); t.must(!did, `a press right after it moved: ${did}`);
    await t.do(() => W.later()); t.must(await press() === 's1/answer', 'a moment later the button does nothing');
  }, {row: {role: 'coordinator'}, talk: [...talk, ...leads]}],
  ...Object.fromEntries(['mouse', 'touch'].map(by => [`held-room-${by}`, [async t => {
    const press = (x, y) => by === 'touch' ? t.p.touchscreen.tap(x, y) : t.p.mouse.click(x, y);
    await t.do(async () => { W.kid(0, {}); W.kid(1, {}); W.short = true; W.asks(2); await W.seen(); W.end(); await W.frames(2); W.up(2); await W.frames(2); W.asks(2, 1); await W.seen(); await W.calm(); W.posts = [] });
    const [x, y] = await t.do(() => { const d = document.querySelector('#log > .askq.over'), b = W.approve(1), [x, y] = W.middle(b), high = Math.max(...[...d.children].map(e => e.getBoundingClientRect().bottom)) - d.getBoundingClientRect().top; const at = y - (d.offsetHeight - high); if (at > d.getBoundingClientRect().bottom) throw new Error('that is not in the room'); return [x, at] });
    await press(x, y); await t.p.waitForTimeout(150); await press(x, y); await t.settle(6); const did = await t.do(() => W.posts.join()); t.must(!did, `two presses in that room: ${did}`);
  }, {row: {role: 'coordinator'}, talk: [...talk, ...leads], touch: by === 'touch'}]])),
  'coordinator': [async t => {
    for (const px of [2, 40, 150]) for (const what of ['text', 'step']) { await t.rest(); await t.up(px); await comes(t, what); await t.still(`${px} px up, ${what}`) }
    await t.rest(); await t.up(40); await comes(t, 'ends'); await t.do(() => W.frames(20)); await t.still('40 px up, the turn ends');
    await t.rest(); await t.atEnd('the end');
  }, {row: {role: 'coordinator'}}],
};

(async () => {
  const jobs = [], got = [];
  for (const engine of engines) for (const [width, viewport] of Object.entries(sizes)) for (const [name, c] of Object.entries(cases)) if (name.includes(only)) jobs.push({engine, width, viewport, name, c});
  const count = jobs.length, browsers = Object.fromEntries(await Promise.all(engines.map(async e => [e, await playwright[e].launch()])));
  // Pictures: /files/640x480-1 is one of that size, /files/gone-1 is not there, and the desktop is 1280 by 800, but for its shot 9. They wait until a case lets them come.
  const picture = async (r, t) => {
    const at = new URL(r.request().url()).pathname, size = /screen$/.test(at) ? !/shot=9/.test(r.request().url()) && [0, 1280, 800] : /files\/(\d+)x(\d+)/.exec(at); await t.held;
    await (size ? r.fulfill({contentType: 'image/svg+xml', body: `<svg xmlns="http://www.w3.org/2000/svg" width="${size[1]}" height="${size[2]}"><rect width="100%" height="100%" fill="teal"/></svg>`}) : r.fulfill({status: 404})).catch(() => {});
  };
  const run = async ({engine, width, viewport, name, c}) => {
    const [act, {row, talk: said = [...talk, ...goes], size = 90, touch = false} = {}] = [c].flat(), context = await browsers[engine].newContext({viewport, hasTouch: touch, reducedMotion: 'reduce', locale: 'en-GB', timezoneId: 'UTC'}), p = await context.newPage(), t = new Tab(p, name);
    p.setDefaultTimeout(8000); p.on('pageerror', e => /^ResizeObserver loop/.test(e.message) || t.wrong.push(e.message)); // that one is no error: WebKit says it when another session opens
    try {
      await p.route('**/*', r => /\/files\/|\/screen$/.test(new URL(r.request().url()).pathname) ? picture(r, t) : new URL(r.request().url()).pathname === '/' ? r.fulfill({contentType: 'text/html', body: page.replace('<html ', '<html data-page="old" ')}) : r.fulfill({status: 204}));
      await p.addInitScript(stand, {talk: said, row, size}); await p.goto('http://workmate.example/#s/s1', {waitUntil: 'domcontentloaded'});
      await p.waitForFunction(() => typeof ses !== 'undefined' && ses?.last && document.querySelector('#log > .a')); await t.do(() => W.frames(3)); await t.do(() => { W.watch() }); await t.rest();
      await Promise.race([act(t), new Promise((_, no) => setTimeout(no, 30000, new Error("it takes too long")).unref())]);
    } catch (e) { t.wrong.push(e.message.split('\n')[0]) } finally { await context.close() }
    got.push({engine, width, name, worst: t.worst, wrong: t.wrong});
  };
  await Promise.all(Array.from({length: Math.min(8, require('os').availableParallelism() * 2)}, async () => { while (jobs.length) await run(jobs.shift()) }));
  await Promise.all(Object.values(browsers).map(b => b.close()));
  // One line for each case, with the most that a text moved in each browser and size.
  const places = engines.flatMap(e => Object.keys(sizes).map(w => [e, w])), one = (n, e, w) => { const x = got.find(g => g.name === n && g.engine === e && g.width === w); return !x ? '' : (x.worst === 999 ? 'gone' : x.worst.toFixed(1)) + (x.wrong.length ? ' ✗' : '') };
  console.log(['px'.padEnd(20), ...places.map(x => x.join(' ').padStart(14))].join(''));
  for (const n of [...new Set(got.map(g => g.name))].sort()) console.log([n.padEnd(20), ...places.map(x => one(n, ...x).padStart(14))].join(''));
  const bad = got.filter(g => g.wrong.length);
  for (const g of bad) console.error(`✗ ${g.name}, ${g.engine} ${g.width}\n    ${g.wrong.slice(0, 6).join('\n    ')}${g.wrong.length > 6 ? `\n    and ${g.wrong.length - 6} more` : ''}`);
  console.log(`${count} cases, ${bad.length} wrong`);
  process.exit(bad.length || !count ? 1 : 0);
})();
