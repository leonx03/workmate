// When the page sounds, and when it stays silent: the real page in a browser, on
// made-up data. It counts what the page starts to play, and nothing is heard.
//
//	node check/sound.js         all of it
//	node check/sound.js tab     only the cases with this in their name
//
// It needs Playwright and nothing else: no server, no Docker, no agent.
const {chromium} = require('playwright');
const fs = require('fs'), path = require('path');
const page = fs.readFileSync(process.env.PAGE || path.join(__dirname, '..', 'web', 'index.html'), 'utf8'), only = process.argv[2] || '';
const NOW = Date.UTC(2026, 0, 14, 12), SECOND = 1000, MINUTE = 60 * SECOND;

// A session, with what the server says that it needs.
const session = (id, state, last, need) => ({id, title: 'Session ' + id, state, computer: 'c1', folder: '/work', account: 'a1', model: 'm1', updated: NOW, last, ...(need && {need: {kind: need, seq: last}})});
const waits = (wait, seq = 11) => ({...session('a', 'running', seq), need: {kind: 'ask', seq, wait}}); // its desktop does
const calm = [session('a', 'running', 10), session('b', 'running', 10), session('c', 'running', 10), session('d', 'idle', 10, 'ready')];
const ON = {on: true, set: 'bell', loud: 'normal'};
// The first tone of each sound tells which one it is.
const KINDS = {880: 'ask', 294: 'stuck', 1047: 'ready'};

// stand takes the place of the server. What it knows is in the browser, so it is
// still there when the page loads again.
function stand({sessions, sound}) {
  if (!localStorage.getItem('server')) {
    localStorage.setItem('server', JSON.stringify(sessions));
    if (sound) localStorage.setItem('sound', JSON.stringify(sound));
  }
  const make = AudioContext.prototype.createDynamicsCompressor, tune = AudioParam.prototype.setValueAtTime;
  // What the page played before it loaded again counts too, and so does a sound
  // that this cut off: the longest one takes two and a half seconds.
  window.sounds = JSON.parse(sessionStorage.getItem('sounds') || '[]');
  let began = -Infinity;
  const note = () => sessionStorage.setItem('sounds', JSON.stringify(sounds));
  AudioContext.prototype.createDynamicsCompressor = function () { sounds.push([]); began = Date.now(); return make.call(this) };
  AudioParam.prototype.setValueAtTime = function (to, at) { if (to > 1) { sounds.at(-1).push(to); note() } return tune.call(this, to, at) }; // the pitch of each tone, not how loud
  addEventListener('pagehide', () => { if (Date.now() - began < 2500) { sounds.at(-1)[0] = 'cut off'; note() } });
  Object.defineProperty(document, 'hidden', {get: () => !!window.away});
  const json = x => new Response(JSON.stringify(x), {headers: {'Content-Type': 'application/json'}}), text = new TextEncoder;
  window.lines = 0;
  window.tell = (kind, data) => line.enqueue(text.encode(`event: ${kind}\ndata: ${JSON.stringify(data)}\n\n`));
  let line;
  window.gone = () => { window.down = true; line.close() };
  window.fetch = async url => {
    const at = String(url).split('?')[0];
    if (window.down) throw new TypeError('no connection');
    if (at === '/api/me') return json({id: 'p1', name: 'phone', mayApprove: true, version: '0.0', page: localStorage.getItem('newer') || 'old'});
    if (at === '/api/live') await new Promise(r => setTimeout(r, 300)); // so that the page may sound before the first list is there
    if (at === '/api/live') return new Response(new ReadableStream({start(c) {
      line = c; lines++;
      tell('state', {sessions: JSON.parse(localStorage.getItem('server')), computers: [{id: 'c1', name: 'desktop', os: 'linux', online: true, folders: ['/work'], accounts: [], rights: []}], devices: [], files: [], notes: []});
    }}));
    if (/\/events$/.test(at)) return json({first: 1, last: 1, events: [{seq: 1, at: Date.now(), kind: 'user', text: 'Hello'}], partial: ''});
    return json({});
  };
}

// Tab is one open page, and what happens to it.
class Tab {
  constructor(p) { this.p = p }
  static async open(context, at = '') {
    const p = await context.newPage(), tab = new Tab(p);
    p.setDefaultTimeout(8000); tab.wrong = []; p.on('pageerror', e => tab.wrong.push(e.message));
    await p.clock.install({time: NOW});
    await p.goto(context.at + '#' + at); await tab.ready();
    return tab;
  }
  // A page that may sound asks for the lock, and gets it if no other tab has it.
  async ready() { await this.p.waitForFunction(() => window.lines > 0 && loaded); await this.settled() }
  // settled waits until the page has done what it was told: a line that comes
  // later has arrived, and the browser had time to begin a sound.
  async settled() {
    await this.p.evaluate(async () => {
      const frame = document.createElement('iframe'); document.body.append(frame);
      const real = ms => new Promise(r => frame.contentWindow.setTimeout(r, ms)), was = on.tick; // the clock of the page itself is ours
      let here = !!window.down; on.tick = () => { here = true };
      while (!here) { tell('tick', 0); await real(20) } // again, because the page can connect anew in between
      on.tick = was; await real(60); frame.remove();
    });
  }
  async row(...rows) {
    await this.p.evaluate(rows => {
      const all = JSON.parse(localStorage.getItem('server'));
      for (const s of rows) { const i = all.findIndex(x => x.id === s.id); if (i < 0) all.push(s); else all[i] = s }
      localStorage.setItem('server', JSON.stringify(all));
      if (!window.down) for (const s of rows) tell('session', s);
    }, rows);
    await this.settled();
  }
  async list() { await this.p.evaluate(() => tell('state', {...state, sessions: JSON.parse(localStorage.getItem('server'))})); await this.settled() }
  // starts that wait for their folder: the server only tells them with the whole list
  async comes(...arrivals) { await this.p.evaluate(arrivals => tell('state', {...state, arrivals}), arrivals.map(([id, n, kind]) => ({id, n, computer: 'c1', folder: '/work/' + id, get: {repo: 'me/' + id}, title: 'Begin', made: {}, ...(kind && {problem: {kind, text: 'It broke off.'}})}))); await this.settled() }
  async later(ms) { // with the sign of life that the server gives every ten seconds
    for (; ms > 0; ms -= 10 * SECOND) { await this.p.clock.runFor(Math.min(ms, 10 * SECOND)); await this.settled() }
  }
  async back() { // the connection, after the page noticed that it was gone
    const was = await this.p.evaluate(() => { window.down = false; return lines });
    await this.p.clock.runFor(2 * SECOND); await this.p.waitForFunction(was => lines > was, was); await this.settled();
  }
  hide(away = true) { return this.p.evaluate(away => { window.away = away; document.dispatchEvent(new Event('visibilitychange')) }, away) }
  kinds() { return this.p.evaluate(() => sounds.map(x => x[0])).then(all => all.map(x => KINDS[x] || x)) }
}

const boss = (state, last, need) => ({...session('e', state, last), role: 'coordinator', ...(need && {need})});
// madeUp plays what can happen to a coordinator, in an order that hangs on the seed: turns that show or not,
// answers to replies, choices, questions, and turns or reports that stand still. Each thing that is new for
// the user has a name here, and sounds once: the first time that the row says that it needs somebody for it.
// Who changes this plays many more, with SOUND_SEEDS as in 1000-1100.
const [from, to] = (process.env.SOUND_SEEDS || '1-13').split('-').map(Number), orders = [...Array(to - from)].map((_, i) => from + i);
function madeUp(seed) {
  let x = seed * 2654435761 >>> 0; const dice = n => { x ^= x << 13; x >>>= 0; x ^= x >>> 17; x ^= x << 5; x >>>= 0; return x % n };
  const want = [], rows = [], heard = new Set; let last = 10, news = 10, held = 0;
  const say = (state, kind, seq, name) => { rows.push(boss(state, last, kind && {kind, seq, ...(kind === 'stuck' && {since: NOW})})); if (kind && !heard.has(name)) { heard.add(name); want.push(kind) } };
  const rests = () => held ? say('idle', 'stuck', held, 'held ' + held) : say('idle', 'ready', news, 'news ' + news);
  heard.add('news 10');
  for (let n = 0; n < 9; n++) {
    const does = dice(6);
    if (does === 0) { news = ++last; if (dice(2)) held = last; else { last += 3; say('running') } if (held) rests() } // an answer to a reply: its report has no room, or goes on into a turn with nothing for the user
    if (does === 1) { last += 2; say('running'); last += 1; say('running', 'ask', last, 'ask ' + last); last += 1; say('running') }
    if (does === 2) { last += 2; say('running'); say('running', 'stuck', last, 'silent ' + last); last += 1; say('running') }
    if (does === 3) { const left = ++last; last += 1; say('running'); if (dice(2)) say('running', 'stuck', last, 'silent ' + last); last += 2; news = left } // a choice, and the turn that left it goes on
    if (does === 4) { last += 3; say('running'); last += 1; news = last; held = 0 }
    if (does === 5) { last += 3; say('running'); last += 2; held = 0 } // nothing for the user
    rests();
  }
  return [want, async t => { for (const row of rows) { await t.row(row); await t.later(11 * SECOND) } }, {sound: {...ON, ready: true}, sessions: [boss('idle', 10, {kind: 'ready', seq: 10})]}];
}

// Each case says what has to sound, in order, over all of its tabs.
const cases = {
  // Silent.
  'loading with questions open': [[], async t => { await t.later(20 * SECOND); await t.list() }, {sessions: [session('a', 'asking', 10, 'ask'), session('b', 'failed', 10, 'stuck'), session('d', 'idle', 10, 'ready')]}],
  'loading again by itself after an update': [['ask'], async t => { // the old page sounds to its end, and the new one knows it
    await t.p.evaluate(() => { window.before = true; localStorage.setItem('newer', 'new'); gone() }); // the server is replaced
    await t.row(session('a', 'asking', 11, 'ask'));
    await t.later(15 * SECOND);
    await t.p.evaluate(() => { window.down = false }); await t.p.clock.runFor(2 * SECOND);
    for (let i = 0; i < 10 && await t.p.evaluate(() => window.before).catch(() => true); i++) await t.p.clock.runFor(2 * SECOND).catch(() => {});
    await t.p.waitForFunction(() => !window.before); await t.ready(); await t.later(20 * SECOND); await t.list();
  }, {sessions: [session('a', 'running', 10), session('b', 'asking', 10, 'ask')], hidden: true}],
  'connecting again without news': [[], async t => { await t.p.evaluate(() => gone()); await t.later(5 * SECOND); await t.back() }, {sessions: [session('a', 'asking', 10, 'ask'), session('b', 'running', 10)]}],
  'the same list and row again': [['ask'], async t => { await t.row(session('a', 'asking', 11, 'ask')); await t.later(20 * SECOND); await t.row(session('a', 'asking', 11, 'ask')); await t.list() }],
  'drawing again and other pages': [['ask'], async t => {
    await t.row(session('a', 'asking', 11, 'ask')); await t.later(20 * SECOND);
    for (const to of ['settings', 's/a', 'new', 's/b', 'settings', '']) { await t.p.evaluate(to => { go(to); draw() }, to); await t.settled() }
  }],
  'an answer': [['ask'], async t => {
    await t.row(session('a', 'asking', 11, 'ask'), session('a', 'asking', 12, 'ask')); await t.later(20 * SECOND);
    await t.row({...session('a', 'asking', 11, 'ask'), last: 13}); await t.later(20 * SECOND); await t.row(session('a', 'running', 14));
  }],
  'a stop by a person, and what somebody else hears': [[], t => t.row(session('a', 'failed', 11), session('b', 'idle', 11))],
  'what goes on by itself': [[], async t => { await t.row({...session('a', 'running', 13), queued: true}); await t.row({...session('b', 'running', 12), parked: true}); await t.list() }],
  'an agent without a sign of life': [['stuck'], async t => { // at its last step, which the page knew, and once
    const quiet = {...session('a', 'running', 10, 'stuck')}; quiet.need.since = NOW - 10 * MINUTE;
    await t.row(quiet); await t.later(20 * SECOND); await t.row(quiet); await t.list(); await t.row(session('a', 'running', 10)); await t.later(20 * SECOND); await t.row(quiet);
  }],
  // A coordinator that ends a turn with nothing for the user: it needs what it needed before, at the same step.
  'a turn with nothing for the user': [['ready'], async t => {
    const boss = (state, last, need) => ({...session('e', state, last), role: 'coordinator', ...(need && {need: {kind: 'ready', seq: need}})});
    await t.row(boss('running', 9)); await t.row(boss('idle', 12, 12)); await t.later(20 * SECOND);
    await t.row(boss('running', 15)); await t.row(boss('idle', 20, 12)); await t.later(20 * SECOND); await t.list(); await t.p.evaluate(() => gone()); await t.later(5 * SECOND); await t.back();
    await t.row({...session('f', 'running', 5), role: 'coordinator'}); await t.row({...session('f', 'idle', 9), role: 'coordinator'}); // its other work is still out
  }, {sound: {...ON, ready: true}}],
  // Its answer ended while work was out, so that is ready only once that work ended, behind a turn that does not show.
  'an answer from before a turn with nothing for the user': [['ready'], async t => {
    const boss = (state, last, need) => ({...session('e', state, last), role: 'coordinator', ...(last > 12 && state === 'idle' && {shown: 12}), ...(need && {need: {kind: 'ready', seq: need}})});
    await t.row(boss('running', 9)); await t.row(boss('idle', 12)); await t.later(20 * SECOND); if ((await t.kinds()).length) throw new Error('it sounds while work is out');
    await t.row(boss('running', 15)); await t.row(boss('idle', 20, 12)); await t.later(20 * SECOND); await t.row(boss('running', 23)); await t.row(boss('idle', 28, 12)); await t.later(20 * SECOND); await t.list();
  }, {sound: {...ON, ready: true}}],
  'the same, and that turn gave no sign of life for a while': [['stuck', 'ready'], async t => {
    const boss = (state, last, need) => ({...session('e', state, last), role: 'coordinator', ...(last > 12 && state === 'idle' && {shown: 12}), ...(need && {need})}), ready = {kind: 'ready', seq: 12};
    await t.row(boss('running', 9)); await t.row(boss('idle', 12)); await t.row(boss('running', 15, {kind: 'stuck', seq: 15, since: NOW - 10 * MINUTE})); await t.later(20 * SECOND);
    await t.row(boss('running', 18)); await t.row(boss('idle', 20, ready)); await t.later(20 * SECOND); await t.list(); await t.row(boss('running', 23)); await t.row(boss('idle', 28, ready)); await t.later(20 * SECOND);
  }, {sound: {...ON, ready: true}}],
  // A choice that a coordinator left, or an answer to a reply, counts from the step where it came. A need of another kind after it takes nothing away.
  'a choice from just before a turn with no sign of life': [['stuck', 'ready'], async t => {
    await t.row(boss('running', 9)); await t.row(boss('running', 13, {kind: 'stuck', seq: 13, since: NOW - 10 * MINUTE})); await t.later(20 * SECOND); await t.row(boss('running', 15)); await t.row(boss('idle', 16, {kind: 'ready', seq: 12})); await t.later(20 * SECOND); await t.list();
  }, {sound: {...ON, ready: true}}],
  'an answer to a reply, and no room for its report': [['stuck', 'ready'], async t => {
    await t.row(boss('idle', 11)); await t.row({...boss('idle', 12), need: {kind: 'stuck', seq: 12}}); await t.later(20 * SECOND); await t.row(boss('running', 15)); await t.row({...boss('idle', 20, {kind: 'ready', seq: 12}), shown: 12}); await t.later(20 * SECOND); await t.list();
  }, {sound: {...ON, ready: true}}],
  'a report without room, right after one that is ready': [['ready', 'stuck'], async t => { await t.row(boss('running', 9)); await t.row(boss('idle', 12, {kind: 'ready', seq: 12})); await t.later(20 * SECOND); await t.row(boss('idle', 12, {kind: 'stuck', seq: 12})); await t.later(20 * SECOND); await t.row(boss('idle', 12, {kind: 'ready', seq: 12})); await t.later(20 * SECOND) }, {sound: {...ON, ready: true}}],
  // The answer itself comes at a step in between: the turn on it sounds if it shows, and else the answer does. Never both.
  'an answer to a reply, and a turn that shows': [['ready'], async t => { await t.row(boss('idle', 10, {kind: 'ready', seq: 10})); await t.row(boss('idle', 14, {kind: 'ready', seq: 10})); await t.row(boss('running', 16)); await t.row(boss('idle', 20, {kind: 'ready', seq: 20})); await t.later(20 * SECOND); await t.list() }, {sound: {...ON, ready: true}, sessions: [boss('idle', 10, {kind: 'ready', seq: 10})]}],
  'an answer to a reply, and a turn with nothing for the user': [['ready'], async t => { await t.row(boss('idle', 14, {kind: 'ready', seq: 10})); await t.row(boss('running', 16)); await t.row({...boss('idle', 20, {kind: 'ready', seq: 14}), shown: 14}); await t.later(20 * SECOND); await t.row(boss('running', 23)); await t.row({...boss('idle', 28, {kind: 'ready', seq: 14}), shown: 14}); await t.later(20 * SECOND); await t.list() }, {sound: {...ON, ready: true}, sessions: [boss('idle', 10, {kind: 'ready', seq: 10})]}],
  ...Object.fromEntries(orders.map(seed => ['made-up order ' + seed, madeUp(seed)])),
  'the setting off': [[], t => t.row(session('a', 'asking', 11, 'ask'), session('b', 'failed', 11, 'stuck')), {sound: {...ON, on: false}}],
  'never chosen': [[], t => t.row(session('a', 'asking', 11, 'ask')), {sound: null}],
  'the open session with somebody at it': [['ask'], async t => {
    await t.later(SECOND); await t.p.locator('#main').click(); await t.row(session('a', 'asking', 11, 'ask'));
    if ((await t.kinds()).length) throw new Error('it sounds for who looks at it');
    await t.later(70 * SECOND); await t.row(session('a', 'asking', 13, 'ask')); // and now nobody is there
  }, {at: 's/a'}],
  'a computer that slept': [['stuck'], async t => {
    await t.p.evaluate(() => localStorage.setItem('server', JSON.stringify(JSON.parse(localStorage.getItem('server')).map(s => s.id === 'a' ? {...s, state: 'asking', last: 11, need: {kind: 'ask', seq: 11}} : s))));
    const was = await t.p.evaluate(() => lines);
    await t.p.clock.fastForward(30 * MINUTE); await t.p.waitForFunction(was => lines > was, was); await t.settled();
    if ((await t.kinds()).length) throw new Error('it sounds for what came while the computer slept');
    await t.later(20 * SECOND); await t.row(session('b', 'failed', 11, 'stuck')); // but for what is new after that
  }],
  'a session that is ready, not chosen': [[], t => t.row(session('a', 'idle', 11, 'ready'))],
  'an older server': [[], t => t.row(session('a', 'asking', 11), session('b', 'failed', 11))],
  // One sound.
  'a question': [['ask'], t => t.row(session('a', 'asking', 11, 'ask'))],
  'stuck': [['stuck'], t => t.row(session('a', 'failed', 11, 'stuck'))],
  'a session that is ready': [['ready'], t => t.row(session('a', 'idle', 11, 'ready')), {sound: {...ON, ready: true}}],
  // A start that waits for its folder needs somebody when it cannot go on, each time once.
  'a start that breaks off': [['stuck', 'stuck'], async t => {
    await t.comes(['x', 1]); if ((await t.kinds()).length) throw new Error('it sounds while it goes on');
    await t.comes(['x', 1, 'broke']); await t.later(20 * SECOND); await t.comes(['x', 1, 'broke']); await t.list(); await t.later(20 * SECOND); await t.comes(['x', 2]); await t.comes(['x', 2, 'broke']);
  }],
  'a start that a person stopped, and that begins': [[], async t => { await t.comes(['x', 1]); await t.comes(['x', 2, 'stopped']); await t.comes(['x', 3]); await t.comes(); await t.row(session('x', 'running', 2)) }],
  'three at once': [['ask'], async t => { await t.row(session('a', 'asking', 11, 'ask'), session('b', 'asking', 11, 'ask'), session('c', 'failed', 11, 'stuck')); await t.later(20 * SECOND); await t.list() }],
  'three in one list, the question first': [['ask'], async t => {
    await t.p.evaluate(() => gone()); await t.row(session('a', 'failed', 11, 'stuck'), session('b', 'asking', 11, 'ask'), session('c', 'asking', 11, 'ask')); await t.later(5 * SECOND); await t.back();
  }],
  'a question while the connection was gone': [['ask'], async t => { await t.p.evaluate(() => gone()); await t.row(session('a', 'asking', 11, 'ask')); await t.later(20 * SECOND); await t.back() }],
  'a second question after ten seconds': [['ask', 'ask'], async t => { await t.row(session('a', 'asking', 11, 'ask')); await t.later(11 * SECOND); await t.row(session('a', 'asking', 15, 'ask')) }],
  'a new session that asks': [['ask'], t => t.row(session('new', 'asking', 3, 'ask'))],
  'a desktop that waits, at the step that the page knows': [['ask'], t => t.row({...session('a', 'running', 10, 'ask')})],
  // A desktop can wait more than once in one step; the app numbers that. The same wait is never new.
  'a second wait of a desktop in the same step': [['ask', 'ask'], async t => { await t.row(waits(1)); await t.later(20 * SECOND); await t.row(waits(2)) }],
  'a second wait of a desktop, after Go on': [['ask', 'ask'], async t => { await t.row(waits(1)); await t.later(20 * SECOND); await t.row(session('a', 'running', 11)); await t.row(waits(2)) }],
  'a second wait of a desktop while the connection was gone': [['ask', 'ask'], async t => { await t.row(waits(1)); await t.later(20 * SECOND); await t.p.evaluate(() => gone()); await t.row(waits(2)); await t.later(5 * SECOND); await t.back() }],
  'a second wait of a desktop, of which the page knew the first': [['ask'], async t => { await t.later(20 * SECOND); await t.row(waits(2)) }, {sessions: [waits(1)]}],
  'the same wait of a desktop': [['ask'], async t => {
    await t.row(waits(1)); await t.later(20 * SECOND); await t.row(waits(1)); await t.p.evaluate(() => gone()); await t.later(5 * SECOND); await t.back();
    await t.row(session('a', 'running', 11)); await t.row(waits(1)); await t.later(20 * SECOND); await t.row(waits(1, 13)); // of a server that began anew
  }],
  'a wait of a desktop behind a question': [['ask', 'ask'], async t => {
    await t.row(waits(1)); await t.later(20 * SECOND); await t.row(session('a', 'asking', 12, 'ask')); await t.later(20 * SECOND); await t.row(waits(1)); // that is answered
  }],
  'a wait of a desktop that somebody called off there': [['ask'], async t => { await t.row(waits(1)); await t.later(20 * SECOND); await t.row(session('a', 'running', 11)); await t.list() }],
  'a hidden page': [['ask'], async t => { await t.hide(); await t.later(MINUTE); await t.row(session('a', 'asking', 11, 'ask')) }],
  'a hidden page with a dead connection': [['ask'], async t => {
    await t.hide(); const was = await t.p.evaluate(() => lines);
    await t.p.evaluate(s => localStorage.setItem('server', JSON.stringify([s])), session('a', 'asking', 11, 'ask'));
    await t.p.clock.runFor(35 * SECOND); await t.p.waitForFunction(was => lines > was, was); await t.settled();
  }],
  'a question soon after one that is ready': [['ready', 'ask'], async t => {
    await t.row(session('a', 'idle', 11, 'ready')); await t.later(5 * SECOND); await t.row(session('b', 'asking', 11, 'ask'));
    await t.later(5 * SECOND); await t.row(session('c', 'failed', 11, 'stuck')); // but that one starts the silence
  }, {sound: {...ON, ready: true}}],
  'stuck soon after one that is ready': [['ready', 'stuck'], async t => { await t.row(session('a', 'idle', 11, 'ready')); await t.later(5 * SECOND); await t.row(session('b', 'failed', 11, 'stuck')) }, {sound: {...ON, ready: true}}],
  'two that are ready': [['ready'], async t => { await t.row(session('a', 'idle', 11, 'ready')); await t.later(5 * SECOND); await t.row(session('b', 'idle', 11, 'ready')) }, {sound: {...ON, ready: true}}],
  // Several tabs, and the setting.
  'a second tab': [['ask', 'stuck'], async (t, more) => {
    const other = await more(), both = f => Promise.all([t, other].map(f));
    await both(x => x.row(session('a', 'asking', 11, 'ask')));
    if ((await other.kinds()).length) throw new Error('both tabs sound');
    await other.later(20 * SECOND); await t.close(); await other.settled(); // the next one takes over
    await other.row(session('b', 'failed', 11, 'stuck'));
  }],
  'a second tab without https': [['ask', 'ask'], async (t, more) => { const other = await more(); await Promise.all([t, other].map(x => x.row(session('a', 'asking', 11, 'ask')))) }, {plain: true}],
  'switched off in another tab': [[], async (t, more) => {
    const other = await more('settings'); await other.p.getByRole('button', {name: 'Sound when a session needs you'}).click(); await t.settled();
    await t.row(session('a', 'asking', 11, 'ask'));
  }],
  'not allowed yet': [['ask'], async t => {
    const says = text => t.p.locator('#sounds').filter({hasText: text}).waitFor();
    await says('Click once on this page to allow the sound'); await t.row(session('a', 'asking', 11, 'ask'));
    if ((await t.kinds()).length) throw new Error('it plays what nobody can hear');
    await t.p.getByRole('heading', {name: 'Sound on this device'}).click(); await says('Once for a question'); await t.settled();
    if ((await t.kinds()).length) throw new Error('the click plays what was before it');
    await t.later(11 * SECOND); await t.row(session('b', 'asking', 11, 'ask'));
  }, {strict: true, at: 'settings'}],
  'switching it on, and listening': [['ask', 'stuck', 'ready', 'stuck'], async t => {
    const press = name => t.p.getByRole('button', {name}).click(), flip = 'Sound when a session needs you';
    await t.p.locator('#sounds').filter({hasText: 'Off.'}).waitFor(); await press(flip); await press('Stuck'); await press('Also when a session is ready'); await t.settled();
    if (await t.p.evaluate(() => document.activeElement.getAttribute('aria-label')) !== 'Also when a session is ready') throw new Error('the focus is gone');
    await t.row(session('b', 'failed', 11, 'stuck')); await t.p.getByRole('combobox', {name: 'How loud'}).waitFor();
  }, {strict: true, sound: null, at: 'settings'}],
};

(async () => {
  // What a browser allows without a click differs, so each case says what it needs.
  const launch = policy => chromium.launch({args: ['--mute-audio', '--autoplay-policy=' + policy]});
  const [free, strict] = await Promise.all([launch('no-user-gesture-required'), launch('document-user-activation-required')]);
  const jobs = Object.entries(cases).filter(([name]) => name.includes(only)), count = jobs.length; let wrong = 0;
  const run = async ([name, [want, act, {sessions = calm, sound = ON, at = '', hidden, plain, ...how} = {}]]) => {
    const context = await (how.strict ? strict : free).newContext({viewport: {width: 1000, height: 780}}), tabs = [], got = [];
    context.at = `http${plain ? '' : 's'}://workmate.example/`;
    await context.route('**/*', r => new URL(r.request().url()).pathname === '/' ? r.fulfill({contentType: 'text/html', body: page.replace('<html ', '<html data-page="old" ')}) : r.fulfill({status: 204}));
    await context.addInitScript(stand, {sessions, sound});
    const open = async at => {
      const t = await Tab.open(context, at); tabs.push(t);
      t.close = async () => { got.push(...await t.kinds()); tabs.splice(tabs.indexOf(t), 1); await t.p.close() };
      return t;
    };
    try {
      const t = await open(at); if (hidden) await t.hide();
      await Promise.race([act(t, open), new Promise((_, no) => setTimeout(no, 20000, new Error('it takes too long')).unref())]);
      for (const x of tabs) { got.push(...await x.kinds()); if (x.wrong.length) throw new Error(x.wrong[0]) }
      if (got.join() !== want.join()) throw new Error(`it sounds ${got.length} times (${got.join(', ') || 'silent'}), not ${want.length} (${want.join(', ') || 'silent'})`);
    } catch (e) { wrong++; console.error(`✗ ${name}: ${e.message.split('\n')[0]}`) } finally { await context.close() }
  };
  await Promise.all(Array.from({length: 4}, async () => { while (jobs.length) await run(jobs.shift()) }));
  await Promise.all([free.close(), strict.close()]);
  console.log(`${count} cases, ${wrong} wrong`);
  process.exit(wrong || !count ? 1 : 0);
})();
