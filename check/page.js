// Opens the page as a person would: on a phone, and in the app's window.
const {chromium, devices} = require('playwright');
const fs = require('fs');
const {press} = require('./press');
const [, , phoneURL, windowURL, waitingURL, id, linked, web, appURL] = process.argv;
const shots = process.env.SHOTS;
// choose opens the list of models and unfolds it: provider, model, effort.
const choose = async (page, provider, model, effort, account) => {
  await page.getByRole('button', {name: / ▾$/}).click();
  const list = page.getByRole('dialog');
  const unfold = async name => {
    const s = list.locator('summary').filter({hasText: name}).first();
    if (!await s.evaluate(x => x.parentElement.open)) await s.click();
  };
  await unfold(provider);
  if (account) await list.getByRole('button', {name: account}).click();
  if (!effort) return list.getByRole('button', {name: model}).click();
  await unfold(model);
  await list.locator('details', {hasText: model}).first().getByRole('button', {name: effort, exact: true}).click();
};
// The computer here has no keeper and no vault, so nothing of a key change shows, and nobody can
// begin one. Settings is open, before and after.
const noKeys = async (name, page, must) => {
  must(!await page.getByText('Key changes', {exact: true}).count() && !await page.locator('[data-k=keys]').count(), `${name}: without a vault there is no way to a key change`);
  must(await page.evaluate(async app => { const x = await (await fetch(app ? '/app/status' : '/api/keychanges')).json(); return app ? !x.vaults : !Object.keys(x.computers).length }, name === 'window'), `${name}: without a vault it hears of none`);
  await page.evaluate(() => go('keys'));
  await page.getByText('There are none. For a new key Workmate needs a vault').waitFor();
  must(!await page.getByRole('button', {name: /^Change a key/}).count(), `${name}: also by its address there is nothing to begin`);
  await page.goBack(); await page.getByRole('heading', {name: 'Settings', exact: true}).waitFor();
};
// On a phone the folders, what is in one, and a session are pages after each other.
const folderOf = (page, name) => page.locator('#list .fo:not(.past)', {hasText: name});
const inIt = (page, title) => page.locator('#in .row', {hasText: title});
// In the page, on made-up data: folders go by their computer, and what is kept of them does not.
const byComputer = () => {
  const was = state, bad = [], must = (ok, what) => ok || bad.push(what), path = '/work/shop', old = kind => kind + '/' + encodeURIComponent(path);
  const c = (id, name) => ({id, name, online: true, folders: ['/work', path], linked: ['/work', path], rights: [{path: '/work', root: true}, {path}], accounts: [], seat: {}});
  const s = (id, computer, more) => ({id, title: id, computer, folder: path, state: 'idle', updated: 1, ...more}), two = [c('b', 'beta'), c('a', 'Alpha')];
  const sessions = [s('a1', 'a', {state: 'asking'}), s('b1', 'b'), s('b2', 'b'), s('b0', 'b', {role: 'coordinator'})];
  try {
    state = {...was, computers: two, sessions, starts: {'work/shop': {role: 'manager'}}};
    const all = folders(), [x, y] = ['a', 'b'].map(id => nodeAt(all, id, path));
    must(x !== y && x.sessions.map(s => s.id).join() === 'a1' && y.sessions.map(s => s.id).sort().join() === 'b0,b1,b2', 'each place has its own sessions');
    must(!x.coordinator && y.coordinator.id === 'b0' && !coordinatorOf('a', path) && coordinatorOf('b', path).id === 'b0', 'each place has its own coordinator');
    must(needing(inside(x)) === 1 && needing(inside(y)) === 0, 'what waits counts at its own computer');
    must(['l', 'new', 'c', 'f'].every(kind => settle(old(kind)) === spotAt(kind, 'a', path)), 'an address without a computer opens the first one that has the folder');
    must(settle('l/' + encodeURIComponent('/nowhere')) === 'l/' + encodeURIComponent('/nowhere') && !nodeAt(all, 'gone', path), 'what is nowhere is not found');
    must(startOf(folderName(two[0], path)).role === 'manager' && startOf(folderName(two[1], path)).role === 'manager', 'what a new session begins with is the same from both');
    must(all.map(x => x.c.name).join() === 'Alpha,beta', 'the computers stand by name');
    state = {...state, computers: two.slice(1), sessions: sessions.slice(0, 1)}; must(folders().length === 1, 'one computer is one place');
    state = {...state, sessions}; must(folders().at(-1).c.removed, 'a computer that was removed keeps its sessions in sight');
  } finally { state = was }
  return bad;
};
// The rows of the first column stay where they are, and what waits counts on one of them.
const underOther = () => {
  const was = state, s = (folder, computer) => ({folder, computer, state: 'idle'}), show = f => `${f.name}=${f.sessions.length}(${f.kids.map(show)})`;
  state = {computers: [{id: 'a', name: 'a', folders: ['C:\\', 'C:\\unused']}, {id: 'b', name: 'b', folders: ['c:/work', '/home/me/work']}], devices: [],
    sessions: [s('C:\\work', 'a'), s('c:/work/', 'b'), s('C:\\work\\shop', 'a'), s('C:\\work\\shop2', 'a'), s('/home/me/work', 'b')]};
  try {
    const now = folders().map(x => x.c.id + ': ' + x.tops.map(show).join(' ')).join('; '), want = 'a: C:=0(unused=0(),work=1(shop=1(),shop2=1())); b: work=1() work=1()';
    return now === want ? [] : [now];
  } finally { state = was }
};
// What works without a folder counts on the row of its computer, or with one computer on a
// row of its own at the end. It is not one whose folder is gone from Workmate.
const withoutFolder = () => {
  const was = state, bad = [], must = (ok, what) => ok || bad.push(what), at = '/home/me/workmate-sessions/n1';
  const c = (id, name) => ({id, name, online: true, folders: ['/work'], linked: ['/work'], rights: [{path: '/work', root: true}], accounts: [], seat: {}, apart: {in: '/home/me/workmate-sessions', accounts: []}});
  const s = (id, computer, more) => ({id, title: id, computer, folder: at, apart: true, state: 'idle', updated: 1, ...more});
  const red = () => rowsOf(folders()).rows.filter(e => e.all && needing(e.all)).map(e => (e.f ? e.f.key : e.bare ? 'without a folder' : e.c.name) + '=' + needing(e.all)).join();
  try {
    state = {...was, computers: [c('a', 'one'), c('b', 'two')], sessions: [s('n1', 'b', {state: 'asking'}), s('n2', 'b')]};
    must(red() === 'two=1', 'with two computers the red sign stands on: ' + red());
    must(!folders().some(x => [...x.all.values()].some(f => f.path.includes('workmate-sessions'))), 'its folder shows as a linked one');
    state = {...state, computers: [c('b', 'two')]}; must(red() === 'without a folder=1' && rowsOf(folders()).rows.at(-1).bare, 'with one computer the red sign stands on: ' + red());
    must(!state.sessions.some(astray), 'it counts as one whose folder is not linked any more');
    state = {...state, sessions: []}; must(!rowsOf(folders()).rows.some(e => e.bare), 'the row stays without such a session');
  } finally { state = was }
  return bad;
};
const rowsStay = () => {
  const was = {state, disk: new Map(disk)}, bad = [], must = (ok, what) => ok || bad.push(what);
  const c = (id, name) => ({id, name, online: true, folders: ['/work', '/tools'], linked: ['/work', '/tools'], rights: [{path: '/work', root: true}, {path: '/tools'}], accounts: [], seat: {}});
  const s = (id, computer, folder, more) => ({id, title: id, computer, folder, state: 'idle', updated: 1, ...more});
  const names = () => rowsOf(folders()).rows.map(e => e.says || (e.f ? e.f.key : e.c.name)).join(), counts = () => rowsOf(folders()).rows.reduce((n, e) => n + (e.all ? needing(e.all) : 0), 0);
  try {
    state = {...was.state, computers: [c('a', 'one'), c('b', 'two')], sessions: [s('1', 'a', '/work/shop'), s('2', 'a', '/work/shop/a/b/c', {state: 'asking'}), s('3', 'b', '/tools/x/y', {state: 'failed'}), s('4', 'b', '/work', {state: 'asking'}),
      s('5', 'b', '/work/shop/deep/er', {role: 'coordinator'}), s('6', 'a', '/work/elsewhere', {parent: '5', state: 'asking'}), s('9', 'b', '/home/me/workmate-sessions/9', {apart: true, state: 'asking'})]};
    for (const id of ['a', 'b']) disk.set(id + '|/work', {on: id, path: '/work', folders: ['shop', 'notes', 'Bakery', 'part 10', 'part 9'].map(name => ({name}))});
    const first = names(), waiting = state.sessions.filter(waits).length;
    must(first === 'one,a|/work,a|/work/Bakery,a|/work/notes,a|/work/part 9,a|/work/part 10,a|/work/shop,Other folders,a|/tools,two,b|/work,b|/work/Bakery,b|/work/notes,b|/work/part 9,b|/work/part 10,b|/work/shop,b|/work/shop/deep/er,Other folders,b|/tools', 'the rows are ' + first);
    must(counts() === waiting && waiting === 5, `${counts()} on the rows of the ${waiting} that wait`);
    const same = (what, change) => { const old = state; state = structuredClone(state); change(state); must(names() === first, what + ' moves a row: ' + names()); must(counts() === state.sessions.filter(waits).length, what + ': the numbers are not all that waits'); state = old };
    same('a session that starts', x => x.sessions.push(s('7', 'a', '/work/notes', {state: 'running', updated: 9}), s('8', 'a', '/work/notes/deep/er', {state: 'asking', updated: 10})));
    same('a session that ends', x => { x.sessions[1].state = 'idle' });
    same('a session that is archived', x => { x.sessions[0].archived = x.sessions[2].archived = true });
    same('a computer that goes away', x => Object.assign(x.computers[0], {online: false, seen: 1, folders: [], rights: null}));
    same('a session without a folder', x => x.sessions.push(s('10', 'a', '/home/me/workmate-sessions/10', {apart: true, state: 'asking', updated: 11})));
    same('both away', x => { for (const y of x.computers) Object.assign(y, {online: false, folders: [], rights: null}) });
  } finally { state = was.state; disk.clear(); for (const [k, v] of was.disk) disk.set(k, v); delete roots.a; delete roots.b; keep('roots', roots) }
  return bad;
};
// climbs goes down through five folders in each other as a person does, two up in one
// press, and then back and forward through all of it. Each opens at the place where it
// was left. In the window the conversation stays, with what was typed.
const LAYERS = ['z-one', 'z-two', 'z-three', 'z-four', 'z-five'];
const climbs = async (page, top, wide) => {
  const open = name => page.evaluate(name => { const f = folders().flatMap(x => [...x.all.values()]).find(f => f.name === name); choose(inFolder(f.c.id, f.path)) }, name), name = () => page.locator('#sub h2').textContent();
  const place = () => page.evaluate(() => Math.round(document.getElementById('in').scrollTop)), left = {}, hash = () => page.evaluate(() => location.hash);
  const is = async (want, how, at = left[want] || 0) => {
    await page.waitForFunction(([want, at]) => document.querySelector('#sub h2')?.textContent === want && Math.abs(document.getElementById('in').scrollTop - at) < 3, [want, at], {timeout: 5000}).catch(async () => { throw new Error(`${how}: it is ${await name()} at ${await place()}, not ${want} at ${at}`) });
  };
  if (wide) await page.getByRole('textbox', {name: 'Message'}).fill('half a sentence');
  await open(top); await is(top, 'the first folder'); const was = await hash(), way = [top, ...LAYERS];
  for (const [i, next] of LAYERS.entries()) {
    const row = page.locator('#in .fo').filter({has: page.getByText(next, {exact: true})}); await row.scrollIntoViewIfNeeded(); left[way[i]] = await place(); await row.click(); await is(next, 'down', 0);
  }
  if (!left[top] || !left['z-two']) throw new Error('nothing had to scroll, so no place is looked at');
  await page.locator('#sub .path button').nth(-2).click(); await is('z-three', 'two up in one press');
  for (const x of ['z-five', 'z-four', 'z-three', 'z-two', 'z-one', top]) { await page.goBack(); await is(x, 'back') }
  for (const x of [...LAYERS, 'z-three']) { await page.goForward(); await is(x, 'forward') }
  const stays = async when => { if (wide && (await hash() !== was || await page.getByRole('textbox', {name: 'Message'}).inputValue() !== 'half a sentence')) throw new Error(when + ': the conversation or what was typed is gone') };
  await stays('after all of it'); await page.reload(); await is('z-three', 'loaded again', await page.locator('#sub h2').waitFor().then(place)); await page.goBack(); await is('z-five', 'back after loading again', 0); await page.goBack(); await is('z-four', 'and once more', 0); await stays('loaded again');
  if (wide) return page.getByRole('textbox', {name: 'Message'}).fill('');
  // On a phone the arrow goes up one by one, and at the top to the list.
  for (let i = 0; await page.locator('#sub').isVisible(); i++) { if (i > 9) throw new Error('the arrow never comes at the list'); const from = await page.locator('#sub .up').getAttribute('aria-label') + await name(); await page.locator('#sub .up').click(); await page.waitForFunction(from => !document.getElementById('sub').checkVisibility() || document.querySelector('#sub .up').getAttribute('aria-label') + document.querySelector('#sub h2').textContent !== from, from) }
  if (!await page.locator('#side').isVisible()) throw new Error('the arrow at the top does not go to the list');
};
// farBack scrolls up until this is there, as a person does: a conversation begins with its last 60
// steps. Then it goes to the end again, where the next question comes.
const farBack = async (page, what) => {
  await page.waitForFunction(() => ses?.last && !ses.busy);
  while (!await what.count()) {
    if (await page.evaluate(() => ses.first <= 1 && !ses.busy) && !await what.count()) throw new Error('it is not in the conversation, also not at its beginning: ' + what);
    await page.locator('#log').evaluate(l => { l.scrollTop = 0 });
    await page.waitForTimeout(100);
  }
  await what.waitFor();
  await page.locator('#log').evaluate(l => { l.scrollTop = l.scrollHeight });
};
// until asks the page again and again, also for what it has to fetch. waitForFunction does not wait
// for that: a promise counts as a yes, so it goes on at once.
const until = async (page, what, is, arg, most = 20000) => {
  for (const end = Date.now() + most; ; await page.waitForTimeout(300)) {
    const it = await page.evaluate(is, arg); if (it) return it;
    if (Date.now() > end) throw new Error('it never came: ' + what);
  }
};
// answersBelow lets a person answer what a thread asks in the conversation of its coordinator: one
// yes in the card, and one no in the list above the message box. The page stays with the coordinator:
// the messages to the thread do not go through its message box.
const answersBelow = async (page, must, shot, where) => {
  const [boss, thread] = await page.evaluate(() => { const s = state.sessions.find(x => x.title === 'The hall'); return [s.parent, s.id] }), sent = [];
  const asks = text => page.evaluate(([id, text]) => call('POST', `/api/sessions/${id}/messages`, {text}), [thread, text]);
  // goesOn waits until the thread ended the turn of that message, with that in its answer.
  const goesOn = (text, says) => until(page, says, async ([id, text, says]) => {
    const {events} = await call('GET', `/api/sessions/${id}/events`), rest = events.slice(events.findLastIndex(e => e.kind === 'user' && e.text === text) + 1);
    return rest.length < events.length && rest.some(e => e.kind === 'text' && e.text.includes(says)) && rest.some(e => e.kind === 'done');
  }, [thread, text, says]);
  const listen = r => { if (r.method() === 'POST' && r.url().endsWith('/answer')) sent.push([r.url().includes(`/api/sessions/${thread}/`), r.postDataJSON()]) };
  page.on('request', listen);
  const yes = `run: echo ${where} > yes-${where}.txt && echo went-on-${where}`, no = `run: echo ${where} > no-${where}.txt`;
  // The first message after a note was written has that note in front, so the made-up model sees no command in it.
  const hello = `hello from the ${where} below`;
  await asks(hello); await goesOn(hello, hello);
  await asks(yes);
  const card = page.locator('#log .askq:not(.over)'), tray = page.locator('#tray');
  await card.getByText('May I use Bash?').waitFor();
  must(await page.evaluate(() => ses.id) === boss && await card.getByText('The hall').isVisible() && await card.locator('.ops button').count() === 2, `a question of a thread shows with its coordinator, on the ${where}, with only two answers`);
  await shot(page, `below-${where}`);
  await page.waitForTimeout(600); // a press right after something moved does nothing
  await card.getByRole('button', {name: 'Approve', exact: true}).click();
  await page.locator('#log .askq.over', {hasText: 'You approved'}).last().waitFor();
  await goesOn(yes, `The tool said: went-on-${where}`);
  await asks(no);
  await card.getByText('May I use Bash?').waitFor();
  await page.locator('.now.below').click();
  await tray.getByText('May I use Bash?').waitFor();
  await shot(page, `below-${where}-list`);
  await page.waitForTimeout(600);
  await tray.getByRole('button', {name: 'Refuse', exact: true}).click();
  await page.locator('#log .askq.over', {hasText: 'You refused'}).last().waitFor({state: 'attached'});
  await goesOn(no, 'The tool did not run');
  await page.locator('.now.below').waitFor({state: 'hidden'}); // the list folds after the last answer
  await tray.waitFor({state: 'hidden'});
  page.off('request', listen);
  // What became of them stays there, also when the page loads again, and the way back from the thread goes to that line.
  await page.reload();
  const line = says => page.locator('#log .askq.over', {hasText: says}).last();
  await line('You approved').waitFor();
  await line('You refused').waitFor();
  must(await line('You approved').getByText('Bash').count() && !await page.locator('#log .askq .ops button').count(), `the lines stay when the page loads again, on the ${where}, and have no buttons`);
  await line('You refused').getByRole('button', {name: 'Open the thread The hall'}).click();
  await page.locator('main .head h2', {hasText: 'The hall'}).waitFor();
  await page.locator('main .upto').click();
  await line('You refused').waitFor();
  must(await page.evaluate(() => ses.id) === boss && await page.evaluate(() => !!document.activeElement.closest('.askq')), 'and back from the thread goes to the line');
  must(true, `a yes and a no there count, on the ${where}, and the thread goes on`);
  must(sent.length === 2 && sent.every(([its, body], i) => its && Object.keys(body).sort().join() === 'id,ok' && body.ok === !i), 'they go to the thread, and only for this one time');
};
// repliesBelow lets a person write to a thread from the conversation of its coordinator. The thread gets
// it as it was typed, once, and the coordinator hears at the end what was written and what came of it.
// It waits until the coordinator has answered that report: a session at work counts for its account, so
// Automatic would take another one for the next message of this check.
const repliesBelow = async (page, must, shot, where) => {
  const [boss, thread] = await page.evaluate(() => { const s = state.sessions.find(x => x.title === 'The hall'); return [s.parent, s.id] }), text = `does the door close, asks the ${where}`, sent = [];
  const listen = r => { if (r.method() === 'POST' && r.url().endsWith('/messages')) sent.push([r.url().includes(`/api/sessions/${thread}/`), r.postDataJSON()]) }, line = page.locator('#log > .told', {hasText: text});
  page.on('request', listen);
  // The page was just loaded again, and the last answer that names the thread can be further back.
  const arrow = page.getByRole('button', {name: 'Reply to the thread The hall', exact: true}).last();
  await farBack(page, arrow);
  await arrow.click();
  const box = page.getByRole('textbox', {name: 'Message to the thread The hall', exact: true});
  await box.fill(text);
  await shot(page, `reply-${where}`);
  await page.getByRole('button', {name: 'Send to this thread', exact: true}).click();
  await line.first().waitFor(); await box.waitFor({state: 'detached'});
  must(await page.evaluate(() => ses.id) === boss, `a reply to a thread goes from the conversation of its coordinator, on the ${where}`);
  await until(page, 'the report about the reply, and what the coordinator said to it', async ([thread, boss, text]) => {
    const of = async id => (await call('GET', `/api/sessions/${id}/events`)).events, all = await of(thread), it = all.filter(e => e.kind === 'user' && e.text === text), rest = all.filter(e => e.seq > it[0]?.seq), up = await of(boss);
    return it.length === 1 && rest.some(e => e.kind === 'text' && e.text.includes(text)) && rest.some(e => e.kind === 'done') && up.some(e => e.told?.seq === it[0].seq && e.told.how === 'done') && up.some(e => e.kind === 'user' && e.from === thread && e.text.split(text).length > 2 && up.some(x => x.kind === 'done' && x.seq > e.seq));
  }, [thread, boss, text]);
  page.off('request', listen);
  must(sent.length === 1 && sent[0][0] && sent[0][1].via === boss && sent[0][1].shows === 'answers' && sent[0][1].text === text, 'the thread gets it once, and the coordinator hears the words and the answer');
  await page.reload();
  const mine = line.filter({hasText: 'You wrote there'}), back = line.filter({hasText: 'The thread answered'});
  await back.waitFor();
  must(await mine.count() === 1 && await mine.getByRole('button', {name: 'Open the thread The hall'}).count() === 1, 'and one line of it stays, also when the page loads again');
  const said = await page.evaluate(async ([thread, text]) => { const {events} = await call('GET', `/api/sessions/${thread}/events`), at = events.findIndex(e => e.kind === 'user' && e.text === text), end = events.findIndex((e, i) => i > at && e.kind === 'done'); return events.slice(at, end).findLast(e => e.kind === 'text').text }, [thread, text]);
  must(await back.count() === 1 && await back.evaluate((d, said) => { const want = document.createElement('div'); want.append(prose(said)); return d.querySelector(':scope > .a').textContent === want.textContent }, said), `the answer of the thread stands in the conversation of its coordinator, in its own words, on the ${where}`);
};
// nothingBelow lets a coordinator say that a turn has nothing for the user. A person began that turn, so it shows.
const nothingBelow = async (page, must) => {
  const boss = await page.evaluate(() => state.sessions.find(x => x.title === 'The hall').parent), why = 'the hall is swept';
  await page.evaluate(([boss, text]) => call('POST', `/api/sessions/${boss}/messages`, {text}), [boss, 'call: nothing_for_user ' + JSON.stringify({why})]);
  await until(page, 'the end of the turn that has nothing for the user', async ([boss, why]) => {
    const {events} = await call('GET', `/api/sessions/${boss}/events`), at = events.findLastIndex(e => e.kind === 'user' && e.text.includes(why));
    return at >= 0 && events.slice(at).some(e => e.kind === 'done') && rowOf(boss).state === 'idle';
  }, [boss, why]);
  const {events} = await page.evaluate(boss => call('GET', `/api/sessions/${boss}/events`), boss), since = events.slice(events.findLastIndex(e => e.kind === 'user' && e.text.includes(why)));
  must(since.some(e => e.kind === 'tool' && e.tool.endsWith('nothing_for_user') && since.some(x => x.kind === 'result' && x.id === e.id && x.ok)), 'a coordinator can say that a turn has nothing for the user');
  must(!since.some(e => e.kind === 'quiet') && await page.locator('#log > .u', {hasText: why}).isVisible() && await page.locator('#log > .turnline').last().isVisible(), 'and a turn that a person began shows anyway');
};
// missedBelow is a server where a question waits for a short time only. A thread asks something, nobody
// answers, and a person asks the coordinator how things are. In the list that then shows, Ask again brings
// the question back and does nothing else, and a yes to the new one counts, once.
const missedBelow = async (page, must, shot) => {
  const file = require('path').join(linked, 'missed.txt'), run = 'echo once >> missed.txt && echo went-on', sent = [];
  const eventsOf = id => page.evaluate(async id => (await call('GET', `/api/sessions/${id}/events`)).events, id);
  await page.goto(phoneURL); await page.waitForFunction(() => state?.computers?.[0]?.accounts?.length);
  const boss = await page.evaluate(async ([folder, text]) => (await call('POST', '/api/sessions', {computer: state.computers[0].id, folder, account: 'own', model: 'own-model', place: 'direct', role: 'coordinator', text})).id, [linked, 'call: start_session ' + JSON.stringify({task: 'run: ' + run, title: 'The hall'})]);
  await page.evaluate(id => go('s/' + id), boss);
  const list = page.locator('#log > .wfy:not(.past)'), thread = () => page.evaluate(() => state.sessions.find(s => s.title === 'The hall')?.id);
  await until(page, 'a yes to the start of a thread', async boss => { const s = rowOf(boss), {events} = await call('GET', `/api/sessions/${boss}/events`), ask = events.findLast(e => e.kind === 'ask'); if (s?.state === 'asking' && ask) await call('POST', `/api/sessions/${boss}/answer`, {id: ask.id, ok: true}).catch(() => {}); return state.sessions.some(s => s.title === 'The hall') }, boss);
  const id = await thread();
  await until(page, 'the end of a question that nobody answers', async id => { const {events} = await call('GET', `/api/sessions/${id}/events`); return events.some(e => e.kind === 'answer' && e.nobody) && rowOf(id).state === 'idle' }, id, 60000);
  await until(page, 'the coordinator at rest', boss => rowOf(boss).state === 'idle' && ses?.below.left === 1, boss);
  must(!await list.count() && await page.locator('.now.below.waits').isVisible(), 'a missed question only counts in the bar, and calmly');
  page.on('request', r => { if (r.method() === 'POST' && r.url().endsWith('/messages')) sent.push([r.url().includes(`/api/sessions/${id}/`), r.postDataJSON()]) });
  await sends(page, 'call: show_waiting {}');
  const card = list.locator('.askq.calm', {hasText: 'The hall'}), asks = list.locator('.askq:not(.calm)', {hasText: 'The hall'});
  await card.getByText('You missed this').waitFor(); await until(page, 'the coordinator at rest', boss => rowOf(boss).state === 'idle', boss);
  must((await eventsOf(boss)).filter(e => e.kind === 'showed').length === 1, 'a question for a status shows the list in the conversation'); await shot(page, 'missed-list');
  await page.waitForTimeout(600); // a press right after something moved does nothing
  await card.getByRole('button', {name: 'Ask again', exact: true}).click();
  await card.getByText('You let it ask again').waitFor(); await asks.getByText('May I use Bash?').waitFor();
  const press = sent.at(-1); must(sent.length === 2 && press[0] && press[1].goOn && press[1].via === boss && press[1].shows === 'answers' && !('text' in press[1]), 'the press goes to the thread, and has no words');
  must(!fs.existsSync(file), 'Ask again does nothing but ask again'); await shot(page, 'missed-asks-again');
  await page.waitForTimeout(600);
  await asks.getByRole('button', {name: 'Approve', exact: true}).click(); await asks.getByText('You approved').waitFor();
  await until(page, 'the thread that goes on', async id => { const {events} = await call('GET', `/api/sessions/${id}/events`); return events.some(e => e.kind === 'text' && e.text.includes('The tool said: went-on')) && rowOf(id).state === 'idle' }, id);
  must(fs.readFileSync(file, 'utf8').trim() === 'once', 'and a yes to the new question counts, once');
  const its = await eventsOf(id); must(its.filter(e => e.kind === 'user').length === 2 && its.filter(e => e.kind === 'ask').length === 2 && await page.evaluate(([id, boss]) => rowOf(id).parent === boss, [id, boss]), 'the thread got one message and stays with its coordinator');
  await until(page, 'a list without anything open', () => ses?.below.left === 0); await list.getByText('Nothing waits any more').waitFor(); await shot(page, 'missed-done');
};
// lockedBelow is a lead that got 40 messages in a row without a person: its server puts them there when lockURL
// is asked. That lead can start nothing. A person answers a card about it, and that alone starts nothing either.
// Then the coordinator sends it a message, and it starts a session again.
const lockedBelow = async (page, must, shot, lockURL) => {
  const sent = [], eventsOf = id => page.evaluate(async id => (await call('GET', `/api/sessions/${id}/events`)).events, id);
  // agrees waits for something, and says yes to each start of a session until then.
  const agrees = async (what, is, arg) => {
    for (const end = Date.now() + 60000; ; await page.waitForTimeout(300)) {
      await page.evaluate(async () => { for (const s of state.sessions.filter(s => s.state === 'asking')) { const ask = (await call('GET', `/api/sessions/${s.id}/events`)).events.findLast(e => e.kind === 'ask'); if (ask) await call('POST', `/api/sessions/${s.id}/answer`, {id: ask.id, ok: true}).catch(() => {}) } });
      const it = await page.evaluate(is, arg); if (it) return it;
      if (Date.now() > end) throw new Error('it never came: ' + what);
    }
  };
  const atRest = (what, ids) => agrees(what, ids => ids.every(id => rowOf(id).state === 'idle'), ids);
  await page.goto(phoneURL); await page.waitForFunction(() => state?.computers?.[0]?.accounts?.[0]?.models?.length);
  const boss = await page.evaluate(async ([folder, text]) => { const c = state.computers[0], a = c.accounts[0]; return (await call('POST', '/api/sessions', {computer: c.id, folder, account: a.id, model: a.models[0].id, place: 'direct', role: 'coordinator', text})).id }, [linked, 'call: start_session ' + JSON.stringify({task: 'look at the door', title: 'The shop', role: 'lead'})]);
  await page.evaluate(id => go('s/' + id), boss);
  const id = await agrees('a lead', () => state.sessions.find(s => s.title === 'The shop')?.id); await atRest('the lead and its coordinator at rest', [id, boss]);
  must(await page.evaluate(async ([id, boss]) => { const s = rowOf(id); return s.role === LEAD && s.parent === boss && !s.own && (await stepsOf({id}, 10)).events[0].at > 0 }, [id, boss]), 'a coordinator starts a lead, and its first step says when');
  const locks = await fetch(`${lockURL}/${id}/${boss}`, {method: 'POST'}); if (!locks.ok) throw new Error('it cannot be locked: ' + await locks.text());
  await page.reload(); await page.waitForFunction(() => online && state.computers[0]?.online && ses?.below.known);
  const starts = 'call: message_session ' + JSON.stringify({session: id, text: 'call: start_session ' + JSON.stringify({task: 'sweep the door', title: 'The door'})}), door = () => page.evaluate(() => state.sessions.find(s => s.title === 'The door')?.parent);
  const said = async n => { await until(page, 'what the lead did with the message', async ([id, n]) => (await call('GET', `/api/sessions/${id}/events`)).events.filter(e => e.kind === 'result').length >= n, [id, n], 60000); await atRest('both at rest', [id, boss]); return (await eventsOf(id)).filter(e => e.kind === 'result').at(-1).text };
  await sends(page, starts); must(/without the user/.test(await said(1)) && !await door(), 'a lead that is locked starts nothing, also if its coordinator asks it to');
  const question = 'Do we take the blue or the green door?'; await sends(page, 'call: leave_choice ' + JSON.stringify({question, options: ['Blue', 'Green'], advice: 1, session: id}));
  const line = page.locator('#log > .cq', {hasText: question}), card = page.locator('#tray .w', {hasText: question}); await line.waitFor(); await atRest('the coordinator at rest', [id, boss]); await page.locator('.now.below').click(); await card.waitFor();
  must(await card.locator('.lk').textContent() === 'The shop is locked. Your answer also lets it go on.', 'the card says that the lead is locked, and that an answer lets it go on'); await shot(page, 'lock-card');
  page.on('request', r => { if (r.method() === 'POST' && r.url().endsWith('/messages')) sent.push([r.url().includes(`/api/sessions/${boss}/`), r.postDataJSON()]) });
  const last = (await eventsOf(id)).at(-1).seq; await page.waitForTimeout(600); // a press right after something moved does nothing
  await card.getByRole('button', {name: /^Blue/}).click(); await line.locator('.of-lk').waitFor();
  must(await line.locator('p').first().textContent() === 'You said: Blue · The shop may go on' && sent.length === 1 && sent[0][0] && sent[0][1].answers && sent[0][1].lets, 'its answer goes with the mark of that lock, and the line that is left says that the lead may go on'); await shot(page, 'lock-lifted');
  await until(page, 'the turn of the coordinator with the answer', async boss => { const {events} = await call('GET', `/api/sessions/${boss}/events`); return events.slice(events.findLastIndex(e => e.answers)).some(e => e.kind === 'done') && rowOf(boss).state === 'idle' }, boss);
  must((await eventsOf(id)).at(-1).seq === last && await page.evaluate(id => rowOf(id).state, id) === 'idle', 'the answer alone starts nothing in the lead');
  await sends(page, starts); await agrees('the session that the lead starts', () => state.sessions.some(s => s.title === 'The door')); must(await door() === id, 'once the coordinator wrote to it, the lead starts a session again');
  await atRest('all at rest', [id, boss]); must(!await page.evaluate(async boss => JSON.stringify(await call('GET', `/api/sessions/${boss}/waiting`)).includes('"lets"'), boss), 'and nothing says any more that it is locked');
};
// renames gives a folder another name in the window, while another page has its old address open with a
// text that was not sent, and puts it back. talks is what a session there does before and after it.
const renames = async (w, other, folder, shot, talks) => {
  const path = require('path'), was = path.join(folder, 'orchard'), now = path.join(folder, 'kitchen garden');
  const is = (kind, at) => page => page.waitForFunction(([kind, at]) => { const x = whereIn(view); return view.startsWith(kind + '/') && plain(x.path) === plain(at) }, [kind, at], {timeout: 30000});
  await w.evaluate(async ([folder, was]) => { await call('POST', '/api/folders/new', {computer: me.id, folder, name: 'orchard'}); await call('POST', '/api/notes', {kind: 'instructions', folder: folderName(computer(me.id), was), name: '', was: 0, text: 'Count the apples.', files: []}) }, [folder, was]);
  fs.writeFileSync(path.join(was, 'apples.txt'), 'nine'); const talk = await talks?.(was);
  const open = (page, kind, at) => page.evaluate(([kind, at]) => go(spotAt(kind, state.computers.find(c => c.online).id, at)), [kind, at]);
  await open(other, 'c', was); await other.getByRole('textbox', {name: 'Message'}).fill('Pick the apples');
  await open(w, 'f', was); await w.getByRole('button', {name: 'Rename', exact: true}).click(); await w.getByRole('textbox', {name: 'Name', exact: true}).fill('kitchen garden');
  const yes = w.locator('main [data-k=ok]:enabled'); await yes.waitFor({timeout: 30000});
  must(/Instructions\s*1/.test(await w.locator('main').innerText()), 'the window says what goes along with a folder'); await shot(w, 'window-rename');
  await yes.click(); await w.getByText('orchard is now called kitchen garden.').waitFor({timeout: 30000}); await is('f', now)(w); await shot(w, 'window-renamed');
  must(!fs.existsSync(was) && fs.readFileSync(path.join(now, 'apples.txt'), 'utf8') === 'nine', 'the window gives a folder another name, on the disk too');
  await is('c', now)(other); must(await other.getByRole('textbox', {name: 'Message'}).inputValue() === 'Pick the apples', 'a page that had it open goes along, with the text that was not sent');
  await open(other, 'f', was); await is('f', now)(other); must(true, 'and the old address finds the new place'); await talk?.(now);
  await open(w, 'f', now); await w.getByRole('button', {name: 'Put it back', exact: true}).click(); await w.getByText('gets its old name back').waitFor(); await yes.waitFor({timeout: 30000}); await yes.click();
  await is('f', was)(w); await is('f', was)(other); await until(w, 'the instructions under the old name', () => state.notes.some(n => /(^|\/)orchard$/.test(n.folder)) && !state.notes.some(n => /kitchen garden$/.test(n.folder)));
  must(!fs.existsSync(now) && fs.readFileSync(path.join(was, 'apples.txt'), 'utf8') === 'nine', 'and puts it back, with its instructions'); await shot(w, 'window-put-back');
};
// moves gives a folder a place in another linked folder and puts it back, in the window. What is in it is a
// repository with work that is in no commit, and that has to be there each time, with what was staged. The
// folder around the new place lets an account in without a question, and the one around it now does not.
const moves = async (w, folder, shot) => {
  const path = require('path'), valley = path.join(folder, 'valley'), hill = path.join(folder, 'hill'), was = path.join(valley, 'well'), now = path.join(hill, 'well');
  const git = (at, ...args) => require('child_process').execFileSync('git', ['-C', at, '-c', 'user.name=Somebody', '-c', 'user.email=somebody@localhost', ...args], {encoding: 'utf8'});
  const change = q => w.evaluate(q => call('POST', '/app/folder/change', q), q), is = at => w.waitForFunction(at => { const x = whereIn(view); return view.startsWith('f/') && plain(x.path) === plain(at) }, at, {timeout: 30000});
  const account = await w.evaluate(async ([folder, valley]) => {
    for (const [at, name] of [[folder, 'valley'], [folder, 'hill'], [valley, 'well']]) await call('POST', '/api/folders/new', {computer: me.id, folder: at, name});
    return allowedIn(computer(me.id), folder).accounts[0].id;
  }, [folder, valley]);
  for (const [at, use] of [[valley, 'ask'], [hill, 'yes']]) {
    await change({folder: at, what: 'link', to: 'yes'});
    for (const [what, to] of [['account', use], ['run', 'ask'], ['net', 'ask']]) await change({folder: at, account, what, to});
  }
  git(was, 'init', '-q', '-b', 'main'); fs.writeFileSync(path.join(was, 'depth.txt'), 'nine\n'); git(was, 'add', 'depth.txt'); git(was, 'commit', '-q', '-m', 'Measure it');
  fs.writeFileSync(path.join(was, 'depth.txt'), 'ten\n'); fs.writeFileSync(path.join(was, 'staged.txt'), 'a bucket\n'); git(was, 'add', 'staged.txt'); fs.writeFileSync(path.join(was, 'loose.txt'), 'a rope\n');
  // work is all that is not in a commit, as git tells it, and the files themselves.
  const work = at => JSON.stringify([git(at, 'status', '--porcelain').split('\n').filter(l => !l.includes('.workmate')), git(at, 'diff'), git(at, 'diff', '--cached'), git(at, 'log', '--format=%H %s'), ...['depth.txt', 'staged.txt', 'loose.txt'].map(f => fs.readFileSync(path.join(at, f), 'utf8'))]), had = work(was);
  const whole = (at, gone) => fs.existsSync(at) && !fs.existsSync(gone) && work(at) === had;
  const yes = w.locator('main [data-k=ok]:enabled'), list = w.getByRole('combobox', {name: 'Into', exact: true}), option = list.locator('option', {hasText: /(^| )hill( \(|$)/});
  // begins opens the page from the button of the folder, and waits until the app said why a place cannot be.
  const begins = async at => { const said = w.waitForResponse(r => r.url().endsWith('/app/folder/move/places')); await w.evaluate(at => { go(''); go(spotAt('f', me.id, at)) }, at); await w.getByRole('button', {name: 'Move', exact: true}).click(); await said; await option.waitFor({state: 'attached'}); await w.waitForTimeout(300) };
  const into = async () => { await list.selectOption(await option.getAttribute('value')); await w.getByRole('heading', {name: 'Goes along', exact: true}).waitFor({timeout: 30000}) };

  // A session that waits for an answer is at work there.
  const id = await w.evaluate(async ([folder, account]) => { const c = computer(me.id), a = accounts(c).find(a => a.id === account); return (await call('POST', '/api/sessions', {computer: c.id, folder, account, model: a.models[0].id, place: 'direct', text: 'hello from the well'})).id }, [was, account]);
  await w.waitForFunction(id => state.sessions.find(s => s.id === id)?.state === 'asking', id, {timeout: 60000});
  await begins(was); await into(); await w.getByText('This is in the way').waitFor(); await shot(w, 'window-move-in-the-way');
  must(await w.locator('main [data-k=ok]').isDisabled() && await w.locator('main .lost').getByRole('button', {name: 'Stop it'}).count() === 1 && whole(was, now), 'a session at work keeps its folder where it is, and the page says which');
  await w.evaluate(id => go('s/' + id), id); await w.locator('.ask').getByText('May this model work here?').waitFor({timeout: 60000}); await press(w.getByRole('button', {name: 'Approve', exact: true}));
  await w.getByText('You said: hello from the well', {exact: true}).waitFor({timeout: 60000}); await w.waitForFunction(id => state.sessions.find(s => s.id === id)?.state === 'idle', id, {timeout: 60000});

  fs.mkdirSync(now); fs.writeFileSync(path.join(now, 'other.txt'), 'not this one'); await begins(was);
  must(await option.evaluate(o => o.disabled && o.textContent.includes('has something with this name')), 'a place that has the name already cannot be chosen, and the list says why');
  must(whole(was, path.join(hill, 'nothing')) && fs.readFileSync(path.join(now, 'other.txt'), 'utf8') === 'not this one', 'and what is there stays as it is'); fs.rmSync(now, {recursive: true});

  // Follow, while a rule of the new place changes between the look and the press.
  await begins(was); await into(); await yes.waitFor({timeout: 30000}); await shot(w, 'window-move');
  const row = w.locator('.then tr', {hasText: 'May work here'}).first(); must(/asks first[\s\S]*yes, more/.test(await row.innerText()) && await yes.innerText() === 'Move, and allow more', 'the page shows what is more at the new place, and its button says so');
  await change({folder: hill, account, what: 'net', to: 'yes'}); await yes.click();
  await w.getByText('so nothing was moved').waitFor({timeout: 30000}); must(whole(was, now), 'what changed after the look keeps the folder where it is');
  must(await w.locator('.then tr', {hasText: 'Use the internet'}).first().isVisible(), 'and the page shows the new table'); await shot(w, 'window-move-changed');
  await yes.click(); await w.getByText('well was moved from valley to hill.').waitFor({timeout: 60000}); await is(now); await shot(w, 'window-moved');
  must(whole(now, was), 'a folder moves into another one, with the work that is in no commit, also what was staged');
  must(await w.evaluate(([id, now]) => plain(state.sessions.find(s => s.id === id).folder) === plain(now), [id, now]), 'and its session goes along');
  await w.evaluate(id => go('s/' + id), id); await w.getByRole('textbox', {name: 'Message'}).fill('hello from the hill'); await w.getByRole('button', {name: 'Send', exact: true}).click();
  await w.waitForFunction(now => [...document.querySelectorAll('#log *')].map(e => e.textContent).some(t => t.startsWith('You said: The user gave the folder of this session another name or place.') && t.includes('it is ' + now + ' now') && t.trim().endsWith('hello from the hill')), now, {timeout: 60000});
  await w.waitForFunction(id => state.sessions.find(s => s.id === id)?.state === 'idle', id, {timeout: 60000}); must(true, 'it goes on there, and hears of the new place');

  await w.evaluate(at => go(spotAt('f', me.id, at)), now); await w.getByRole('button', {name: 'Put it back', exact: true}).click(); await w.getByRole('columnheader', {name: 'After, in valley'}).waitFor({timeout: 30000}); await yes.waitFor({timeout: 30000}); await shot(w, 'window-move-back');
  await yes.click(); await is(was); must(whole(was, now), 'it goes back with a table of its own, and all work is still there');

  // Keep: the account asks at the new place too, where another folder does not.
  await begins(was); await into(); await w.getByRole('button', {name: /^Keep what counts now/}).click(); await w.getByRole('button', {name: /^Keep what counts now/, pressed: true}).waitFor(); await yes.waitFor({timeout: 30000}); await shot(w, 'window-move-keep');
  await yes.click(); await w.getByText('well was moved from valley to hill.').waitFor({timeout: 60000}); await is(now); must(whole(now, was), 'with the rules that count now it moves too, with all work');
  await w.waitForFunction(at => plain(rightsOf(computer(me.id), at).path) === plain(at), now, {timeout: 30000});
  must(await w.evaluate(([hill, now, account]) => { const use = at => ruleOf(rightsOf(computer(me.id), at), account).use || 'yes'; return use(now) === 'ask' && use(hill) === 'yes' }, [hill, now, account]), 'and then those count there, whatever the folder around it has');
  await w.getByRole('button', {name: 'Leave it here', exact: true}).click(); await w.getByRole('button', {name: 'Put it back', exact: true}).waitFor({state: 'detached'});
  must(await w.evaluate(async at => !(await call('GET', '/app/status')).renamed?.some(e => plain(e.path) === plain(at)), now) && whole(now, was), 'and after “Leave it here” it stays');
};
// renamesOnPhone gives a folder another name on a phone and puts that back. Then the app closes when the
// folder has its new name and the server does not know that yet, and finishes it once it is open again.
const renamesOnPhone = async (p, folder, shot, app) => {
  const path = require('path'), was = path.join(folder, 'pear trees'), now = path.join(folder, 'herb garden'), last = path.join(folder, 'rose garden');
  const is = at => p.waitForFunction(at => { const x = whereIn(view); return view.startsWith('f/') && plain(x.path) === plain(at) }, at, {timeout: 60000}), yes = p.locator('main [data-k=ok]:enabled');
  const names = async name => { await p.getByRole('button', {name: 'Rename', exact: true}).click(); await p.getByRole('textbox', {name: 'Name', exact: true}).fill(name); await yes.waitFor({timeout: 60000}) };
  await p.evaluate(async folder => { const c = state.computers.find(c => c.online); await call('POST', '/api/folders/new', {computer: c.id, folder, name: 'pear trees'}) }, folder);
  await p.evaluate(async was => { const c = state.computers.find(c => c.online); await call('POST', '/api/notes', {kind: 'instructions', folder: folderName(c, was), name: '', was: 0, text: 'Count the pears.', files: []}); go(spotAt('f', c.id, was)) }, was);
  fs.writeFileSync(path.join(was, 'pears.txt'), 'six'); const has = at => fs.existsSync(at) && fs.readFileSync(path.join(at, 'pears.txt'), 'utf8') === 'six';
  await names('herb garden'); must(/Instructions\s*1/.test(await p.locator('main').innerText()), 'the phone says what goes along with a folder'); await shot(p, 'phone-rename');
  await yes.click(); await p.getByText('pear trees is now called herb garden.').waitFor({timeout: 60000}); await is(now); await shot(p, 'phone-renamed');
  must(!fs.existsSync(was) && has(now), 'a phone gives a folder another name, on the disk too');
  await p.getByRole('button', {name: 'Put it back', exact: true}).click(); await yes.waitFor({timeout: 60000}); await yes.click(); await is(was);
  await until(p, 'the instructions under the old name', () => state.notes.some(n => /(^|\/)pear trees$/.test(n.folder)) && !state.notes.some(n => /herb garden$/.test(n.folder)));
  must(!fs.existsSync(now) && has(was), 'and puts it back, with its instructions'); await shot(p, 'phone-put-back');
  await app('deaf'); await names('rose garden'); await yes.click();
  for (let n = 0; !fs.existsSync(last) && n < 600; n++) await p.waitForTimeout(100);
  must(has(last), 'the app gave it its new name'); await app('close');
  await p.locator('main').getByText('stopped while it renamed this folder').waitFor({timeout: 90000}); await shot(p, 'phone-stopped');
  must(!await p.locator('main').getByRole('button', {name: 'Rename', exact: true}).count(), 'an app that stops halfway shows on the phone, and nothing can be asked meanwhile');
  await app('open'); await p.getByText('pear trees is now called rose garden.').waitFor({timeout: 90000}); await is(last);
  must(!fs.existsSync(was) && has(last), 'and once it is open again it finishes that'); await shot(p, 'phone-finished');
};
// choicesBelow lets a coordinator leave a choice about its thread, and a person answer it with a button.
// The coordinator ended its turn by then, and the answer begins a new one. This waits for the end of that too.
const choicesBelow = async (page, must, shot, where) => {
  const [boss, thread] = await page.evaluate(() => { const s = state.sessions.find(x => x.title === 'The hall'); return [s.parent, s.id] }), question = `Which colour for the door, asks the ${where}?`, sent = [];
  // rests waits until the coordinator ended a turn after its last message with these words.
  const rests = (what, words) => until(page, what, async ([boss, words]) => {
    const {events} = await call('GET', `/api/sessions/${boss}/events`), at = events.findLastIndex(e => e.kind === 'user' && e.text.includes(words));
    return at >= 0 && events.slice(at).some(e => e.kind === 'done') && rowOf(boss).state === 'idle';
  }, [boss, words]);
  await page.evaluate(([boss, text]) => call('POST', `/api/sessions/${boss}/messages`, {text}), [boss, 'call: leave_choice ' + JSON.stringify({question, options: ['Blue', 'Green'], advice: 1, why: 'The shop is blue too.', session: thread})]);
  await rests('the end of the turn that left a choice', question);
  const line = page.locator('#log > .cq', {hasText: question}), bar = page.locator('.now.below'), tray = page.locator('#tray');
  await line.waitFor(); await bar.waitFor();
  must(await page.evaluate(() => ses.id) === boss && await line.count() === 1, `a choice of a coordinator waits after its turn, on the ${where}`);
  await bar.click();
  await tray.getByText(question).waitFor();
  must(await tray.locator('.opts button').count() === 3, 'with a button for each option, and one for other words');
  await shot(page, `choice-${where}`);
  await page.waitForTimeout(600); // a press right after something moved does nothing
  const listen = r => { if (r.method() === 'POST' && r.url().endsWith('/messages')) sent.push([r.url().includes(`/api/sessions/${boss}/`), r.postDataJSON()]) };
  page.on('request', listen);
  await tray.getByRole('button', {name: /^Blue/}).click();
  await line.getByText('You said: Blue').waitFor();
  await rests('what the coordinator said to the answer', 'The hall: Blue');
  page.off('request', listen);
  const {events} = await page.evaluate(boss => call('GET', `/api/sessions/${boss}/events`), boss), it = events.filter(e => e.kind === 'user' && e.answers && e.choice?.question === question);
  must(sent.length === 1 && sent[0][0] && sent[0][1].text === 'Blue' && it.length === 1 && it[0].answers.id === sent[0][1].answers && it[0].choice.option === 1, 'the answer goes to the coordinator, once');
  must(events.some(e => e.seq > it[0].seq && e.kind === 'text' && e.text.includes('The hall: Blue')), 'and its model gets it as a message, with the thread that it is about');
  await bar.waitFor({state: 'hidden'}); await tray.waitFor({state: 'hidden'});
  await page.reload();
  await line.getByText('You said: Blue').waitFor();
  must(await line.count() === 1 && !await line.getByRole('button').count(), 'and its line stays, also when the page loads again');
};
// sends types a message, and waits until it left the box.
const sends = async (page, text) => { await page.getByRole('textbox', {name: 'Message'}).fill(text); await page.getByRole('button', {name: 'Send', exact: true}).click(); await page.waitForFunction(() => !document.querySelector('.cmp textarea').value) };
// withoutLine sends messages while the answer gets lost, without a connection, and with a page that loads again
// in between. The server gets each once and in order, and the page shows each once.
const withoutLine = async (page, must, shot, errors) => {
  const strip = page.locator('.wm'), send = text => sends(page, text);
  const posts = /\/api\/sessions\/\w+\/messages$/, all = url => url.pathname.startsWith('/api/'), names = [];
  // is waits until the session rests, and compares what the server has and what the page shows of these. After a new
  // connection the steps can be there before the rows that belong to them, and then an old row says that it rests. So
  // the row and the steps on the page have to be as new as the last message, and all is read in the same moment.
  const is = async (what, ...texts) => {
    const [kept, shown] = await until(page, what, async texts => {
      const has = (await call('GET', `/api/sessions/${ses.id}/events`)).events.filter(e => e.kind === 'user' && texts.includes(e.text)), last = has.at(-1), row = rowOf(ses.id);
      if (!has.some(e => e.text === texts.at(-1)) || row.state !== 'idle' || row.last < last.seq || ses.last < last.seq || document.querySelector('.wm').checkVisibility()) return null;
      return [has.map(e => e.text), [...document.querySelectorAll('#log > .u')].filter(e => e.checkVisibility()).map(e => e.textContent).filter(t => texts.includes(t))];
    }, texts);
    must(kept.join('|') === texts.join('|') && shown.join('|') === texts.join('|'), `${what}: the server has ${kept.join(', ')}, and the page shows ${shown.join(', ')}`);
  };
  const cut = async () => { await page.route(all, r => r.abort()); await page.evaluate(() => { connect() }); await page.waitForFunction(() => !online) }, back = async () => { await page.unroute(all); await page.waitForFunction(() => online && ses.synced) };
  // It arrives, and only the answer gets lost. So it goes once more, under the same name.
  let lose = true; await page.route(posts, async r => { names.push(r.request().postDataJSON().id); if (!lose) return r.continue(); lose = false; await r.fetch(); await r.abort() });
  await send('the answer to this gets lost'); await is('a message of which only the answer got lost arrives once', 'the answer to this gets lost'); await page.unroute(posts);
  must(new Set(names).size === 1, 'and it goes under one name');
  const three = ['the first without a line', 'the second without a line', 'the third without a line'];
  await cut(); for (const text of three) await send(text);
  await strip.getByText('3 not sent yet').waitFor(); await strip.getByText('No connection. They are only on this device.').waitFor();
  must(await strip.getByRole('button', {name: 'Send now'}).count() === 0 || !await strip.getByRole('button', {name: 'Send now'}).isVisible(), 'without a connection nothing can be sent now'); await shot(page, 'without-line');
  await back(); await is('three without a connection arrive once and in order', ...three);
  await cut(); await send('this one waits for a person'); await page.reload(); await strip.getByText('Not sent yet').waitFor(); await back(); await page.waitForTimeout(1500);
  must(!await page.evaluate(async () => (await call('GET', `/api/sessions/${ses.id}/events`)).events.some(e => e.text === 'this one waits for a person')), 'after loading again it does not go by itself');
  await strip.getByRole('button', {name: 'Send again'}).click(); await is('after Send again it arrives once', 'this one waits for a person');
  await page.reload(); await is('and the page shows them so after loading again', ...three, 'this one waits for a person');
  for (let i = errors.length; i--;) if (/ERR_FAILED/.test(errors[i])) errors.splice(i, 1); // these were meant to be
};
// whileItWorks sends two messages during a command, and takes one back. The model reads the other right after that
// command, in the same turn, and the page shows it there. What the made-up model gets then is looked at in agents_test.go.
const whileItWorks = async (page, must, shot) => {
  const strip = page.locator('.wm'), reads = 'read this while you work', gone = 'this one is taken back', shown = text => page.locator('#log > .u:visible', {hasText: text}).count();
  await sends(page, 'run: for i in $(seq 20); do sleep 1; done; echo held');
  await page.locator('.ask').getByText('May I use Bash?').waitFor(); await press(page.getByRole('button', {name: 'Approve', exact: true}));
  await page.waitForFunction(() => /^Bash: /.test(document.querySelector('.now.busy')?.children[1]?.textContent));
  await sends(page, reads); await strip.getByText('Not sent yet').waitFor(); await sends(page, gone); await strip.getByText('2 not sent yet').waitFor(); await strip.getByText('The agent reads them when this step is done.').waitFor();
  await strip.getByRole('button', {name: 'Send now'}).waitFor(); // it comes once the computer said that its agent can do that
  must(!await shown(reads) && !await shown(gone) && await strip.getByRole('button', {name: 'Send now'}).isVisible(), 'what a person sends while the agent works waits in the strip, with Send now'); await shot(page, 'waits');
  await page.waitForTimeout(600); // a press right after something moved does nothing
  await strip.getByRole('button', {name: 'Remove: ' + gone}).click(); await strip.getByText('Not sent yet').waitFor();
  await until(page, 'the end of the turn that a message joined', async text => { const {events} = await call('GET', `/api/sessions/${ses.id}/events`); return rowOf(ses.id).state === 'idle' && events.slice(events.findLastIndex(e => e.kind === 'user' && e.text === text)).some(e => e.kind === 'done') }, reads, 60000);
  const all = (await page.evaluate(() => call('GET', `/api/sessions/${ses.id}/events`))).events, turn = all.slice(all.findLastIndex(e => e.kind === 'user' && /echo held$/.test(e.text))), at = is => turn.findIndex(is), id = turn.find(e => e.kind === 'user' && e.text === reads).id, back = turn.find(e => e.kind === 'back')?.id;
  must(at(e => e.kind === 'result') < at(e => e.kind === 'read' && e.id === id) && at(e => e.kind === 'read' && e.id === id) < at(e => e.kind === 'done') && turn.filter(e => e.kind === 'done').length === 1, 'the model reads it right after the step, in the same turn');
  must(turn.some(e => e.kind === 'back' && e.ok) && !turn.some(e => e.text === gone || /^(read|got)$/.test(e.kind) && e.id === back), 'and what was taken back is never read');
  for (const again of [false, true]) { if (again) await page.reload(); await page.locator('#log > .u:visible', {hasText: reads}).waitFor(); must(await shown(reads) === 1 && !await shown(gone) && !await strip.isVisible(), 'it stands in the conversation once' + (again ? ', also when the page loads again' : '')) }
};
// readNow sends two messages during a command and presses Send now. The model reads both at once, in the same turn, while
// the command goes on. A small phone shows all that a person needs for that.
const readNow = async (page, must, shot) => {
  const strip = page.locator('.wm'), texts = ['read this at once', 'and this too'], button = strip.getByRole('button', {name: 'Send now'}), was = page.viewportSize();
  await sends(page, 'run: for i in $(seq 25); do sleep 1; done; echo later');
  await page.locator('.ask').getByText('May I use Bash?').waitFor(); await press(page.getByRole('button', {name: 'Approve', exact: true}));
  await page.waitForFunction(() => /^Bash: /.test(document.querySelector('.now.busy')?.children[1]?.textContent));
  for (const text of texts) await sends(page, text);
  await strip.getByText('2 not sent yet').waitFor(); await button.waitFor();
  await page.setViewportSize({width: 390, height: 400}); await page.waitForTimeout(600); // a press right after something moved does nothing
  const boxes = await Promise.all([button, page.getByRole('textbox', {name: 'Message'}), page.getByRole('button', {name: 'Send', exact: true})].map(x => x.boundingBox()));
  must(boxes.every(b => b && b.x >= 0 && b.y >= 0 && b.x + b.width <= 390.5 && b.y + b.height <= 400.5), 'on a phone of 390 by 400 Send now, the message box and Send are wholly there'); await shot(page, 'send-now-small');
  await page.setViewportSize(was); await page.waitForTimeout(600); await button.click();
  await until(page, 'both messages read', async texts => { const {events} = await call('GET', `/api/sessions/${ses.id}/events`), turn = events.slice(events.findLastIndex(e => e.kind === 'user' && /echo later$/.test(e.text))); return texts.every(t => turn.some(e => e.kind === 'read' && e.id === turn.find(u => u.kind === 'user' && u.text === t).id)) }, texts, 8000);
  await until(page, 'the end of that turn', () => rowOf(ses.id).state === 'idle'); await shot(page, 'sent-now');
  const of = async () => { const {events} = await page.evaluate(() => call('GET', `/api/sessions/${ses.id}/events`)); return events.slice(events.findLastIndex(e => e.kind === 'user' && /echo later$/.test(e.text))) }, turn = await of();
  must(turn.filter(e => e.kind === 'done').length === 1 && !turn.some(e => e.kind === 'halt' || e.kind === 'stopped') && turn.some(e => e.kind === 'result' && /background/.test(e.text)), 'the model reads both at once, the turn has one end, and the command goes on');
  for (const text of texts) must(await page.locator('#log > .u:visible', {hasText: text}).count() === 1, 'it stands in the conversation once: ' + text);
  must(!await strip.isVisible(), 'and nothing waits any more');
  for (const end = Date.now() + 60000; (await of()).filter(e => e.kind === 'done').length < 2; await page.waitForTimeout(500)) if (Date.now() > end) throw new Error('the end of the command never came'); // the agent hears of it, and says something then
  await until(page, 'rest', () => rowOf(ses.id).state === 'idle');
};
const must = (ok, what) => { if (!ok) throw new Error(what); console.log('✓ ' + what) };

(async () => {
  const browser = await chromium.launch();
  const phone = await browser.newContext({...devices['Galaxy S24'] || devices['Pixel 7'], colorScheme: 'dark'});
  const p = await phone.newPage();
  phone.setDefaultTimeout(12000);
  const errors = [];
  p.on('pageerror', e => errors.push(e.message));
  p.on('console', m => m.type() === 'error' && errors.push(m.text()));
  const shot = async (page, name) => { if (shots) await page.screenshot({path: `${shots}/${name}.png`}) };
  if (windowURL === 'missed') { // the check of only that, see missed_test.go
    phone.setDefaultTimeout(40000); await missedBelow(p, must, shot).catch(async e => { await shot(p, 'missed-wrong'); throw e });
    must(!errors.length, 'no errors in the page ' + errors.join('; ')); return browser.close();
  }
  if (windowURL === 'lock') { // the check of only that, see locked_test.go. Its server stops once in between
    phone.setDefaultTimeout(40000); await lockedBelow(p, must, shot, waitingURL).catch(async e => { await shot(p, 'lock-wrong'); throw e });
    const wrong = errors.filter(e => !/Failed to load resource|ERR_|Failed to fetch/.test(e)); must(!wrong.length, 'no errors in the page ' + wrong.join('; ')); return browser.close();
  }

  await p.goto(waitingURL);
  await p.getByText('Almost there').waitFor();
  must(await p.getByRole('button', {name: 'New session', exact: true}).isDisabled(), 'a device that waits sees only that');
  await shot(p, 'waiting');
  errors.length = 0; // the refusals above are meant to be
  await p.goto(phoneURL);
  // Where the folder is depends on the computer; its name is the last part of it.
  const place = linked.split(/[\\/]/).pop();
  // home goes back to the folders, and shelf to what is in the folder of this check.
  const home = async () => {
    while (await p.locator('#side').isHidden()) {
      const was = p.url();
      await p.locator('.back:visible, .up:visible').first().click();
      await p.waitForFunction(was => location.href !== was, was);
    }
  };
  // The folder has a coordinator, so it opens that, with a tab for the rest of the folder.
  const shelf = async () => { await home(); await folderOf(p, place).first().click(); await p.getByRole('button', {name: 'Folder', exact: true}).click(); await p.locator('#in .boss').waitFor() };
  const client = () => p.locator('#in .fo', {hasText: /^client/});
  await folderOf(p, place).first().waitFor();
  await shot(p, 'list');
  await shelf();
  await inIt(p, 'hello from the phone').waitFor();
  must(true, 'the folder shows the session');
  await shot(p, 'folder-open');
  await inIt(p, 'hello from the phone').click();
  await p.getByText('You said: still there?').waitFor();
  must(true, 'the session shows its steps');

  await choose(p, 'Local', 'own-model');
  await p.getByRole('textbox', {name: 'Message'}).fill('go on with this');
  await p.getByRole('button', {name: 'Send'}).click();
  await p.getByText(/The new message:\s*go on with this/).waitFor();
  await p.locator('#head').getByText('own-model').waitFor();
  must(true, 'a person changes the model in the session');
  await p.getByRole('textbox', {name: 'Message'}).fill('run: echo page > page.txt');
  await p.getByRole('button', {name: 'Send'}).click();
  await p.locator('.ask').getByText('May I use Bash?').waitFor();
  await p.locator('.now.asks', {hasText: 'Waits for you'}).waitFor();
  await shot(p, 'ask');
  await press(p.getByRole('button', {name: 'Approve', exact: true}));
  await p.locator('.ln', {hasText: 'echo page >'}).filter({hasText: /^Approved/}).waitFor({state: 'attached'});
  await p.getByText('The tool said:').last().waitFor();
  must(true, 'a request is approved with one tap');
  await p.locator('.now', {hasText: 'Ready'}).waitFor();
  must(await p.locator('.run').last().isVisible() && !await p.locator('.ln', {hasText: /^Approved/}).last().isVisible(), 'the steps are one line from the start, and the page says whose turn it is');
  await p.waitForFunction(() => /Done in/.test(document.querySelector('#log').lastElementChild.previousElementSibling?.textContent));
  await shot(p, 'session');
  // A step that takes a while: the bar has its time, and that of the whole turn.
  await p.getByRole('textbox', {name: 'Message'}).fill('run: for i in 1 2 3 4 5; do sleep 1; done; echo slow');
  await p.getByRole('button', {name: 'Send'}).click();
  await p.locator('.ask').getByText('May I use Bash?').waitFor();
  await press(p.getByRole('button', {name: 'Approve', exact: true}));
  await p.waitForFunction(() => { const [head, what, step, turn] = [...document.querySelector('.now.busy')?.children || []].map(e => e.textContent); return head === 'Working' && /^Bash: /.test(what) && /^\d+s$/.test(step) && /^\d+s$/.test(turn) });
  must(await p.locator('.ln:visible', {has: p.locator('.spin')}).count() === 1, 'a turn says what it does now and for how long, and that step stays in sight');
  await shot(p, 'working');
  await p.locator('.now', {hasText: 'Ready'}).waitFor();
  // Two subagents at the same time. Each opens with only its own steps, and a question can be answered there too.
  const ran = () => p.evaluate(() => [...document.querySelector('#log').children].filter(e => e.says?.[0] === 'Bash').length);
  await p.getByRole('textbox', {name: 'Message'}).fill('together: run: echo 1 > one.txt also: run: echo 2 > two.txt');
  await p.getByRole('button', {name: 'Send'}).click();
  const part = p.locator('#log .block button.t', {hasText: 'part 1'});
  await p.locator('#log .ask', {hasText: 'one.txt'}).waitFor();
  await p.locator('#log .ask', {hasText: 'two.txt'}).waitFor();
  await part.click();
  await p.locator('#head h2', {hasText: 'part 1'}).waitFor();
  await p.locator('#log .ask', {hasText: 'one.txt'}).waitFor();
  must(await p.locator('#log .ask').count() === 1 && await ran() === 1, 'a subagent opens with its own steps and its own question');
  await shot(p, 'subagent-asks');
  await press(p.getByRole('button', {name: 'Approve', exact: true}));
  await p.locator('#head', {hasText: 'done'}).waitFor();
  await p.locator('#log .ln', {hasText: /^Approved/}).waitFor();
  await p.locator('#log').getByText('The tool said:').waitFor();
  must(true, 'it goes on while it is open, and ends with its report');
  await shot(p, 'subagent');
  await p.locator('main .upto').click();
  await p.locator('#log .ask', {hasText: 'two.txt'}).waitFor();
  await p.waitForFunction(() => document.activeElement?.matches('.block button.t') && document.activeElement.textContent.includes('part 1'));
  // The page begins with the steps that it kept; the answer comes right after them.
  await p.locator('#log .ask', {hasText: 'one.txt'}).waitFor({state: 'detached'});
  must(await p.locator('#log .ask').count() === 1, 'the bar goes back to its row, and its answered question is gone there');
  await press(p.getByRole('button', {name: 'Approve', exact: true}));
  await p.locator('.now', {hasText: 'Ready'}).waitFor();
  // The page can have loaded more or less of the conversation, so this looks at the steps themselves.
  const theirs = await p.evaluate(async () => { const all = (await call('GET', `/api/sessions/${ses.id}/events`)).events.filter(e => e.parent && e.kind === 'tool'); return [all.length, all.filter(e => ses.tools.has(e.id)).length] });
  must(theirs[0] >= 2 && theirs[1] === 0, `the conversation does not show the steps of subagents: ${theirs[1]} of ${theirs[0]}`);
  // Whether it fits the model that is chosen.
  await choose(p, 'Claude', /^Opus/, 'low', 'Automatic');
  await p.getByText('Another account gets the last part').waitFor();
  await choose(p, 'Local', 'own-model');
  await p.getByRole('textbox', {name: 'Message'}).fill('word '.repeat(48000));
  await p.getByText('This message is about 60K, and own-model holds 66K').waitFor();
  p.once('dialog', d => d.dismiss());
  await p.getByRole('button', {name: 'Send'}).click();
  must((await p.getByRole('textbox', {name: 'Message'}).inputValue()).length > 1000, 'the page warns before a message that does not fit');
  await shot(p, 'too-long');
  await p.getByRole('textbox', {name: 'Message'}).fill('');
  must(await p.locator('.fits').isHidden(), 'and says nothing when it fits');
  await withoutLine(p, must, shot, errors);
  await whileItWorks(p, must, shot);
  await readNow(p, must, shot);
  await require('./files.js')(p, must, shot);
  // How full the conversation is, and compacting it.
  const meter = p.getByRole('button', {name: /^Context: \d+K of 66K$/});
  await meter.waitFor();
  await p.getByRole('textbox', {name: 'Message'}).fill('fill: 1500');
  await p.getByRole('button', {name: 'Send'}).click();
  await p.getByText('lorem-lorem').last().waitFor();
  await p.waitForFunction(() => !state.sessions.some(s => s.state === 'running'));
  await meter.click();
  await p.getByText('Limit for own-model').waitFor();
  must(!await p.evaluate(() => document.documentElement.scrollWidth > innerWidth), 'the context of the session fits the phone');
  must(await p.locator('#fill .mt').evaluate(m => { const w = m.clientWidth, [i, u] = [m.querySelector('i').clientWidth, m.querySelector('u').offsetLeft]; return i > w * .1 && i < w * .5 && u > w * .6 && u < w * .75 }), 'the bar shows how full it is, and where it is compacted');
  await shot(p, 'context');
  // The slider begins at twice what the instructions and tools take, so a new tool moves that. This takes the lowest that it allows.
  const [least, most, fixed] = await p.evaluate(() => { const s = document.querySelector('#fill input[type=range]'); return [+s.min, +s.max, state.sessions.find(x => x.id === ses.id).context.fixed] });
  must(least >= fixed * 2 && least < most, `a person can set a limit from ${least} to ${most}, with ${fixed} of instructions and tools`);
  const comes = (what, is) => p.waitForFunction(is, least).catch(async () => { throw new Error(`waited in vain for ${what} ${least}: the server has ${JSON.stringify(await p.evaluate(() => state.rooms))}`) });
  await p.getByRole('slider').evaluate((s, to) => { s.value = to; s.dispatchEvent(new Event('change')) }, least);
  await comes('the limit', to => state.rooms?.['own/own-model']?.limit === to);
  await p.getByRole('button', {name: /^Manual/}).click();
  await comes('compacting by hand, which keeps the limit', to => state.rooms['own/own-model'].manual && state.rooms['own/own-model'].limit === to);
  must(await p.getByRole('slider').count() === 0, 'a person chooses a limit for a model, or compacts by hand');
  await p.evaluate(() => { const s = structuredClone(state.sessions.find(x => x.id === ses.id)); s.context.used = 41000; ses.gauge.button.click(); on.session(s) });
  await p.getByText('Room for 3K more.').waitFor();
  await shot(p, 'context-near');
  await p.getByRole('button', {name: 'Set to automatic'}).click();
  await p.waitForFunction(() => !state.rooms['own/own-model'].manual);
  await p.getByRole('button', {name: /^Context: /}).click();
  await p.getByRole('textbox', {name: 'What must stay'}).fill('the name of the file');
  await p.getByRole('button', {name: 'Compact now'}).click();
  await p.getByText('Compacted', {exact: true}).waitFor();
  await p.getByText('A made-up summary').waitFor();
  must(true, 'a person has the conversation compacted, and reads the summary');
  await shot(p, 'compacted');
  must(await p.evaluate(() => { // the line about what was asked, without a step that the server does not have
    const text = 'Asked: **this** [one](https://example.com)\n' + 'word '.repeat(2000), d = gaveLine({ok: true, text, more: 2}), [b, box] = d.children; $('log').append(d);
    const shut = box.hidden; b.click(); const is = shut && !box.hidden && box.textContent === text && b.textContent === 'Your question was given back · with 2 later messages' && document.documentElement.scrollWidth <= innerWidth && box.clientHeight <= innerHeight / 2 + 1;
    d.remove(); return is;
  }), 'what was given back is one line, which opens and shows exactly that text');
  const wide = await p.evaluate(() => document.documentElement.scrollWidth > innerWidth);
  must(!wide, 'nothing is wider than the phone');
  const edges = await p.evaluate(() => ['#log>.a', '#log>.end', '.who', '.cmp', '#log'].map(q => {
    const e = document.querySelector(q), r = e.getBoundingClientRect(), s = getComputedStyle(e);
    return q === '#log' ? [r.left + parseFloat(s.paddingLeft), r.left + e.clientWidth - parseFloat(s.paddingRight)] : [r.left, r.right];
  }).map(x => x.map(Math.round).join(' to ')));
  must(new Set(edges).size === 1, 'the conversation and the message box share their edges: ' + edges.join(', '));
  await choose(p, 'Claude', /^Opus/, 'low', 'Automatic');
  must(await p.getByRole('button', {name: /^Opus .* · low · automatic ▾$/}).isVisible(), 'provider, model, effort and the account that Workmate chooses');
  must(!await p.evaluate(() => document.documentElement.scrollWidth > innerWidth), 'the choice of effort fits too');
  await shot(p, 'effort');
  await p.getByRole('button', {name: / ▾$/}).click();
  await p.getByRole('dialog').locator('summary', {hasText: 'Local'}).click();
  must(!await p.evaluate(() => document.documentElement.scrollWidth > innerWidth), 'the list fits the phone');
  await shot(p, 'models');
  const old = p.getByRole('dialog').getByText('Opus 5.5', {exact: true});
  must(!await old.isVisible(), 'an older model stays out of the way');
  await p.getByRole('dialog').locator('summary', {hasText: 'More models'}).click();
  must(await old.isVisible(), 'more models shows the older ones');
  await shot(p, 'more');
  await p.getByRole('button', {name: 'Close'}).click();

  await home();
  await p.getByRole('button', {name: 'Settings', exact: true}).click();
  await p.getByText('Linked devices').waitFor();
  must(await p.locator('.it').getByText('Seat 2', {exact: true}).isVisible(), 'the phone shows the accounts of a computer');
  await p.getByText(/of [\d.]+ GB is free/).waitFor();
  must(true, 'the phone shows the memory of a computer');
  await shot(p, 'settings');
  await noKeys('phone', p, must);
  await p.goBack();
  await p.getByRole('button', {name: 'New session', exact: true}).click();
  must(await p.getByRole('button', {name: /^Opus .* · medium · automatic ▾$/}).isVisible(), 'a new session begins with the newest Opus on medium');
  await shot(p, 'new');
  await p.goBack();

  await shelf();
  const row = inIt(p, 'echo one > same.txt');
  await row.getByText('#7 changes requested · checks running').waitFor();
  await shot(p, 'list-prs');
  await row.click();
  const link = p.getByRole('link', {name: /#7 changes requested/});
  must(await link.getAttribute('href') === 'https://github.com/someone/thing/pull/7', 'a session links its pull requests and says what the reviewers think');
  must(!await p.evaluate(() => document.documentElement.scrollWidth > innerWidth), 'the pull requests fit on the phone');
  must(await link.evaluate(a => { const [x, y] = [...a.children].map(e => e.getBoundingClientRect()); return x.right <= y.left && a.children[0].scrollWidth <= Math.ceil(x.width) }), 'the state does not run into the title');
  await shot(p, 'prs');
  await p.goBack();

  must(await row.getByText('waiting for you').isVisible(), 'a review that asks for changes waits for a human');
  await inIt(p, 'echo two > same.txt').getByText('waiting for CI').waitFor();
  must(true, 'checks that run wait for CI');
  const order = await p.locator('#in .part .row').allInnerTexts(), nth = title => order.findIndex(t => t.includes(title));
  must(nth('echo one') < nth('echo two') && nth('echo two') < nth('hello from seat 2'), 'what waits for a human stands first');
  const wrong = await p.evaluate(() => {
    const was = state, {id: on, folders: [folder]} = state.computers.find(c => c.online), pr = (state, checks) => ({state, checks, number: 1, repo: 'a/b'}), there = {folder: '/not/linked/any/more'}, away = {...there, computer: 'away'};
    state = {...was, computers: [...was.computers, {id: 'away', name: 'away', online: false, folders: [], linked: [folder]}]};
    try { return [
      ['human', {state: 'asking'}], ['human', {state: 'failed'}], ['human', {prs: [pr('review', 'passed')]}], ['human', {prs: [pr('approved', 'failed')]}],
      ['ci', {prs: [pr('review', 'passed')], landings: [{repo: 'a/b', number: 1}]}], ['human', {prs: [pr('changes', 'passed')], landings: [{repo: 'a/b', number: 1}]}], ['ci', {role: 'coordinator', landings: [{repo: 'a/b', number: 1}]}],
      ['human', {prs: [pr('changes', 'running')]}], ['ci', {prs: [pr('draft', 'running')]}], ['ci', {prs: [pr('merged'), pr('review', 'running')]}],
      ['agent', {state: 'running', queued: true}], ['agent', {state: 'running', computer: 'off'}], ['busy', {state: 'running'}],
      ['inactive', {}], ['inactive', {prs: [pr('merged'), pr('closed')]}],
      ['archived', {archived: true}], ['archived', {archived: true, state: 'failed'}], ['archived', {archived: true, state: 'running', computer: 'off'}], ['human', {archived: true, state: 'asking'}],
      ['busy', {...there, state: 'running'}], ['human', {...there, state: 'asking'}], ['agent', {...away, state: 'running'}], ['human', {...away, state: 'asking'}],
      ['inactive', {...there, apart: true}], ['human', {...there, apart: true, state: 'failed'}], ['archived', {...there, apart: true, archived: true}],
      ['archived', there], ['archived', {...there, state: 'failed'}], ['archived', {...away, archived: true, state: 'asking'}],
    ].filter(([want, s]) => group({state: 'idle', computer: on, folder, ...s}) !== want).map(x => JSON.stringify(x)) } finally { state = was }
  });
  must(!wrong.length, 'each session is in the group it belongs in' + wrong.map(x => '\n  not ' + x).join(''));
  const mixed = await p.evaluate(byComputer);
  const moved = await p.evaluate(rowsStay), bare = await p.evaluate(withoutFolder);
  must(!bare.length, 'what works without a folder counts at its computer, and is not archived by itself' + bare.map(x => '\n  not: ' + x).join(''));
  must(!moved.length, 'the rows of the folders stay where they are, and all that waits counts once' + moved.map(x => '\n  not: ' + x).join(''));
  must(!mixed.length, 'the same path on two computers is two folders' + mixed.map(x => '\n  not: ' + x).join(''));
  // One line for each piece of work: the first row of the table in the plan that fits. Of the
  // track, + is done, ! is now, ? is not known, - is none, and * rests on what the coordinator said.
  const lines = await p.evaluate(() => {
    const was = state, {id: on, folders: [folder]} = state.computers.find(c => c.online), wrong = [];
    const s = (id, more) => ({id, title: id.toUpperCase(), parent: 'c', computer: on, folder, state: 'idle', at: 50, updated: 50, ...more});
    const pr = (state, more) => ({prs: [{repo: 'example/shop', number: 1, title: '', state, ...more}]});
    const said = (step, ...others) => ({work: {step, at: 40, with: others.map(([id, as, at = 40]) => ({id, as, at}))}});
    const run = {state: 'running'}, asks = {state: 'asking'}, fail = {state: 'failed'}, none = 'build? review? PR checks merge', ofM = {parent: 'm'};
    const is = (what, list, ...want) => {
      const coordinator = {...s('c', {role: 'coordinator', parent: ''}), ...list.find(x => x.coordinator)?.coordinator}; state = {...was, sessions: [coordinator, ...list.filter(x => !x.coordinator)]};
      const mark = {done: '+', now: '!', unknown: '?', none: '-'}, now = piecesOf(coordinator).map(p => `${p.title} (${p.who.map(w => w.s.id)}) ${p.word}, ${p.group}: ${p.track.map(t => t.name + (mark[t.is] || '') + (t.said ? '*' : '')).join(' ')}`);
      if (now.join('\n') !== want.join('\n')) wrong.push(`${what}: ${now.join(' / ')}, not ${want.join(' / ')}`);
    };
    const one = (what, more, want) => is(what, [s('a', more)], 'A (a) ' + want), atWork = {coordinator: run};
    try {
      one('1', asks, 'asks you, you: ' + none);
      one('2', {...run, computer: 'off'}, 'not reachable, rest: ' + none);
      one('3, without a word', fail, 'stopped, you: ' + none);
      one('3, after it', {...fail, ...said('building')}, 'stopped, you: build!* review PR checks merge');
      one('3, no sign of life', {...run, ...said('building'), need: {kind: 'stuck', seq: 1, since: 60}}, 'no sign, you: build!* review PR checks merge');
      is('3, no sign of life of the thread of a lead', [s('m', {role: 'manager'}), s('x', {...run, ...ofM, need: {kind: 'stuck', seq: 1, since: 60}})], 'M (m) no sign, you: ' + none);
      one('4, building', {...run, ...said('building')}, 'building, go: build!* review PR checks merge');
      one('4, fixing', {...run, ...said('fixing')}, 'fixing, go: build+* review!* PR checks merge');
      one('4, fixing checks', {...run, ...said('fixing'), ...pr('review', {checks: 'failed'})}, 'fixing, go: build+* review- PR+ checks!* merge');
      one('4, fixing conflicts', {...run, ...said('fixing'), ...pr('review', {checks: 'passed', merge: 'conflicts'})}, 'fixing, go: build+* review- PR+ checks+ merge!*');
      is('4, in review', [s('a', said('review', ['r', 'review'])), s('r', run)], 'A (a,r) in review, go: build+* review!* PR checks merge');
      is('5, not the reviewer', [s('a', {...run, ...said('review', ['r', 'review'])}), s('r')], 'A (a,r) working, go: build+* review!* PR checks merge');
      is('5, only the reviewer', [s('a', said('building', ['r', 'review'])), s('r', run)], 'A (a,r) working, go: build!* review PR checks merge');
      one('5', run, 'working, go: ' + none);
      is('5, a lead with work out', [s('m', {role: 'manager'}), s('x', {...run, ...ofM})], 'M (m) working, go: ' + none);
      one('6', pr('review', {checks: 'failed', merge: 'conflicts'}), 'conflicts, you: build? review? PR+ checks merge!');
      is('6, the coordinator is at work', [atWork, s('a', pr('review', {merge: 'conflicts'}))], 'A (a) conflicts, go: build? review? PR+ checks? merge!');
      is('7', [atWork, s('a', pr('changes', {checks: 'failed'}))], 'A (a) changes requested, you: build? review! PR checks merge');
      one('8', pr('approved', {checks: 'failed'}), 'checks failed, you: build? review+ PR+ checks! merge');
      is('8, the coordinator is at work', [atWork, s('a', pr('review', {checks: 'failed'}))], 'A (a) checks failed, go: build? review? PR+ checks! merge');
      const lands = {landings: [{repo: 'Example/Shop', number: 1, state: 'waiting'}]}, green = 'merges when green, go: build? review? PR+ checks! merge';
      is('8b', [{coordinator: lands}, s('a', pr('review', {checks: 'running'}))], 'A (a) ' + green);
      is('8b, after its checks passed', [{coordinator: lands}, s('a', pr('review', {checks: 'passed', merge: 'ready'}))], 'A (a) ' + green);
      is('8b, its computer is off', [{coordinator: {...lands, computer: 'off'}}, s('a', pr('review', {checks: 'running'}))], 'A (a) ' + green);
      is('8b, a lead asked for it', [s('m', {role: 'manager', ...lands}), s('x', {...pr('review', {checks: 'running'}), ...ofM})], 'M (m) ' + green);
      is('8b, but its checks failed', [{coordinator: lands}, s('a', pr('review', {checks: 'failed'}))], 'A (a) checks failed, you: build? review? PR+ checks! merge');
      is('8b, but somebody works on it', [{coordinator: lands}, s('a', {...run, ...pr('review', {checks: 'running'})})], 'A (a) working, go: build? review? PR+ checks! merge');
      is('8b, but it is merged', [{coordinator: lands}, s('a', pr('merged'))], 'A (a) merged, done: build? review? PR+ checks? merge+');
      is('8b, of another repository', [{coordinator: {landings: [{repo: 'example/other', number: 1, state: 'waiting'}]}}, s('a', pr('review', {checks: 'running'}))], 'A (a) checks running, go: build? review? PR+ checks! merge');
      one('9', pr('draft', {checks: 'running'}), 'checks running, go: build? review? PR+ checks! merge');
      one('10', {...pr('review', {checks: 'passed', merge: 'ready'}), ...said('fixing')}, 'ready to merge, you: build+* review- PR+ checks+ merge!');
      is('10, after a review', [s('a', {...pr('review', {checks: 'passed', merge: 'ready'}), ...said('review', ['r', 'review'])}), s('r')], 'A (a,r) ready to merge, you: build+* review+* PR+ checks+ merge!');
      one('10, without any checks', pr('review', {merge: 'ready'}), 'pull request open, rest: build? review? PR! checks merge');
      one('11', pr('approved'), 'approved, you: build? review+ PR+ checks? merge!');
      one('12', {...pr('draft'), ...said('ready')}, 'ready for review, rest: build+* review!* PR checks merge');
      one('13, a draft', pr('draft', {checks: 'passed'}), 'draft, rest: build? review? PR! checks merge');
      one('13', {...pr('review'), ...said('building')}, 'pull request open, rest: build+* review- PR! checks merge');
      one('14', {...fail, ...said('building'), at: 30}, 'stopped, you: build!* review PR checks merge');
      is('14, not of a helper', [s('a', said('fixing', ['h', 'building'])), s('h', {...fail, at: 30})], 'A (a,h) ready, rest: build+* review!* PR checks merge');
      one('15, merged', pr('merged'), 'merged, done: build? review? PR+ checks? merge+');
      one('15, merged with checks that passed', pr('merged', {checks: 'passed'}), 'merged, done: build? review? PR+ checks+ merge+');
      one('15, merged, and of one nobody told how its checks went', {prs: [...pr('merged', {checks: 'passed'}).prs, ...pr('merged', {number: 2}).prs]}, 'merged, done: build? review? PR+ checks? merge+');
      one('15, merged after it said ready', {...pr('merged'), ...said('ready')}, 'merged, done: build+* review- PR+ checks? merge+');
      one('15, closed after it said ready', {...pr('closed'), ...said('ready')}, 'closed, done: build+* review- PR+ checks merge');
      one('15, merged after it stopped and the coordinator said ready', {...fail, ...pr('merged'), ...said('ready'), at: 30}, 'merged, done: build+* review- PR+ checks? merge+');
      one('3, stopped after its pull request was merged', {...fail, ...pr('merged'), ...said('ready')}, 'stopped, you: build+* review!* PR checks merge');
      one('12, one of two is merged', {prs: [...pr('merged').prs, ...pr('review', {number: 2}).prs], ...said('ready')}, 'ready for review, rest: build+* review!* PR checks merge');
      one('15, closed', pr('closed'), 'closed, done: build? review? PR+ checks merge');
      one('16', {}, 'ready, rest: ' + none);
      one('16, after a word', said('building'), 'ready, rest: build!* review PR checks merge');
      is('no words at all, from an older server', [s('a', {...run, at: undefined}), s('b', {...fail, at: undefined}), s('d', {at: undefined})].map((x, i) => ({...x, updated: 90 - i})), 'A (a) working, go: ' + none, 'B (b) stopped, you: ' + none, 'D (d) ready, rest: ' + none);
      // Who belongs to which piece. Nobody at work goes out of sight.
      is('the first session is deleted', [s('h', run)], 'H (h) working, go: ' + none);
      is('the first session is put away', [s('a', {archived: true, ...said('review', ['h', 'review']), ...pr('review', {checks: 'failed'})}), s('h', asks)], 'A (h) asks you, you: build+* review!* PR checks merge');
      is('all of it is put away', [s('a', {archived: true, ...said('review', ['h', 'review'])}), s('h', {archived: true}), s('b', {archived: true, ...fail})]);
      const gone = {folder: '/not/linked/any/more'};
      one('its folder is not linked any more', {...gone, ...said('ready'), ...pr('review')}, 'ready for review, rest: build+* review!* PR checks merge');
      one('its folder is not linked, and it stopped', {...gone, ...fail}, 'stopped, you: ' + none);
      is('its folder is not linked, and it is put away', [s('a', {...gone, archived: true, ...fail})]);
      is('a thread of a lead of which the folder is not linked', [s('m', {role: 'manager', ...gone}), s('x', {...ofM, ...gone, ...pr('changes')})], 'M (m) changes requested, you: build? review! PR checks merge');
      is('put away, and at work after all', [s('a', {archived: true, ...run})], 'A (a) working, go: ' + none);
      is('a helper in two pieces', [s('a', said('review', ['h', 'review', 40])), s('b', {...said('review', ['h', 'review', 45]), updated: 40}), s('h', run)], 'A (a) ready, rest: build+* review!* PR checks merge', 'B (b,h) in review, go: build+* review!* PR checks merge');
      is('a helper of a helper', [s('a', said('review', ['b', 'review'])), s('b', said('review', ['h', 'review'])), s('h', {...asks, updated: 40})], 'A (a,b) ready, rest: build+* review!* PR checks merge', 'H (h) asks you, you: ' + none);
      is('two that help each other', [s('a', {...run, ...said('review', ['b', 'review'])}), s('b', {...run, ...said('review', ['a', 'review']), updated: 40})], 'A (a) working, go: build+* review!* PR checks merge', 'B (b) working, go: build+* review!* PR checks merge');
      is('a helper of another coordinator', [s('a', said('review', ['h', 'review'])), s('h', {...run, parent: 'z'})], 'A (a) ready, rest: build+* review!* PR checks merge');
      is('a lead as a piece', [s('m', {role: 'manager'}), s('x', {...asks, ...ofM})], 'M (m) asks you, you: ' + none);
      is('a lead with a pull request of its thread', [s('m', {role: 'manager'}), s('x', {...pr('review', {checks: 'running'}), ...ofM})], 'M (m) checks running, go: build? review? PR+ checks! merge');
      is('a lead goes on after a thread that stopped', [s('m', {role: 'manager', ...run}), s('x', {...fail, ...ofM})], 'M (m) working, go: ' + none);
      is('a lead at rest does not', [s('m', {role: 'manager'}), s('x', {...fail, ...ofM})], 'M (m) stopped, you: ' + none);
    } finally { state = was }
    return wrong;
  });
  must(!lines.length, 'each piece of work has the word, the group and the track it should have' + lines.map(x => '\n  ' + x).join(''));
  const tree = await p.evaluate(underOther);
  must(!tree.length, 'each folder is under the one it is in, on its own computer' + tree.map(x => '\n  not: ' + x).join(''));
  await home();
  must(await folderOf(p, place).first().getByLabel('waiting for human').isVisible(), 'a folder says that something in it waits');
  await shot(p, 'folders-first');
  await shelf();
  const seat = inIt(p, 'hello from seat 2');
  await seat.click();
  const menu = () => p.getByRole('button', {name: 'Archive or delete'}).click();
  await menu();
  await shot(p, 'put-away');
  must(!await p.evaluate(() => document.documentElement.scrollWidth > innerWidth), 'the choice to archive or delete fits');
  await p.getByRole('button', {name: 'Archive', exact: true}).click();
  await seat.waitFor({state: 'detached'});
  must(await p.locator('#in .row').count() > 0 && !/archived/i.test(await p.locator('#sub').innerText()), 'an archived session is gone from its folder');
  await home();
  await p.getByRole('button', {name: 'Settings', exact: true}).click();
  await p.locator('.it', {hasText: 'Archived sessions'}).getByRole('button', {name: 'Open'}).click();
  const put = p.locator('.pg.past > .it', {hasText: 'hello from seat 2'});
  await put.getByText('Take back').waitFor();
  await shot(p, 'archived');
  await put.getByRole('button', {name: /^Take back/}).click();
  await put.waitFor({state: 'detached'});
  await p.locator('main').getByRole('button', {name: 'Back', exact: true}).click();
  await shelf();
  await seat.click();
  must(true, 'the page for archived sessions has it, and puts it back in its folder');
  await menu();
  p.once('dialog', d => d.accept());
  await p.getByRole('button', {name: 'Delete', exact: true}).click();
  await p.waitForFunction(() => !location.hash.slice(1) && !document.querySelector('#side').textContent.includes('hello from seat 2') && !document.querySelector('#sub').textContent.includes('hello from seat 2'));
  must(!await p.evaluate(() => JSON.stringify(localStorage).includes('hello from seat 2')), 'a deleted session is gone, also from the phone');

  // From the folders to a session: a new folder, and work in it.
  await shelf();
  await p.getByRole('button', {name: /^New session in /}).click();
  await p.getByRole('button', {name: 'New folder'}).click();
  await p.getByLabel('Name of the new folder').fill('../out');
  await p.getByRole('button', {name: 'Make'}).click();
  await p.getByText('a name cannot').waitFor();
  must(errors.splice(0).every(e => e.includes('400')), 'a new folder cannot be made outside the one that is chosen');
  await p.getByLabel('Name of the new folder').fill('client');
  await p.getByRole('button', {name: 'Make'}).click();
  await p.waitForFunction(() => document.querySelector('select[aria-label=Folder]')?.selectedOptions[0].textContent.endsWith(' / client'));
  await p.getByText(/^The rules of /).waitFor();
  await p.getByRole('textbox', {name: 'Message'}).fill('hello from a new folder');
  await p.getByRole('button', {name: 'Start'}).click();
  await p.getByText('You said: hello from a new folder', {exact: true}).waitFor();
  await p.locator('#head summary').click();
  must(/[\\/]client$/.test(await p.locator('#head dd').first().textContent()) && await p.getByText('the folder itself').isVisible(), 'a session in a new folder says where it works');
  await shot(p, 'where');
  await shelf();
  await client().click();
  await inIt(p, 'hello from a new folder').waitFor();
  must(!await p.evaluate(() => document.documentElement.scrollWidth > innerWidth), 'the folders fit on the phone');
  await shot(p, 'folders');
  // And one from the page of a folder, by the real app: it is on the disk, and in the list at once.
  await shelf();
  const garden = () => p.locator('#in .fo', {hasText: /^garden/}), newOne = () => p.locator('#in').getByRole('button', {name: 'New folder in ' + place, exact: true}), itsName = p.locator('#in').getByLabel('Name of the new folder');
  await newOne().click();
  await itsName.fill('../out'); await itsName.press('Enter');
  await p.locator('#in').getByRole('alert').getByText('A name cannot').waitFor();
  must(errors.splice(0).every(e => e.includes('400')) && !fs.existsSync(linked + '/../out'), 'a folder in the second column cannot be made outside the one that is open');
  await itsName.fill('garden'); await p.locator('#in').getByRole('button', {name: 'Make', exact: true}).click();
  await garden().waitFor();
  must(!await itsName.count() && fs.statSync(linked + '/garden').isDirectory(), 'a new folder is in the list at once, and on the disk');
  await newOne().click(); await itsName.fill('garden'); await itsName.press('Enter');
  await p.locator('#in').getByRole('alert').getByText('There is something with this name already.').waitFor();
  must(errors.splice(0).every(e => e.includes('400')), 'a name that is taken is refused');
  await itsName.press('Escape');
  must(!await itsName.count() && await newOne().evaluate(e => e === document.activeElement), 'Escape closes it');

  await shelf();
  must(/\blead\b/.test(await inIt(p, 'keep_tasks').innerText()), 'a session with the stored word for a lead shows as one');
  await inIt(p, 'keep_tasks').click();
  await p.locator('#log > .block .s').nth(2).waitFor();
  must((await p.locator('#log > .block .s').evaluateAll(l => l.map(e => e.className.split(' ')[1]))).join() === 'done,busy,todo' && await p.locator('.block .done[title="It is clean."]').count() === 1, 'the steps of a lead are one block under its newest answer');
  must(!await p.evaluate(() => document.documentElement.scrollWidth > innerWidth), 'and fits');
  must(!/manager/i.test(await p.locator('body').innerText()), 'and no text says manager');
  must(!await p.getByRole('button', {name: /^Who works/}).count(), 'a lead without a coordinator has no page with who works');
  await p.locator('.sl', {hasText: '1 decided'}).click(); await p.locator('#leadin').getByText('The door stays blue.', {exact: true}).waitFor();
  must(await p.locator('#leadin').getByText('1 of 3 done').count() === 1 && await p.locator('.s .t', {hasText: 'Sweep the hall'}).count() === 1, 'its state opens above that, with what it decided, and no step stands there twice');
  await p.locator('.sl').click(); await p.locator('#leadin').waitFor({state: 'detached'});
  await shot(p, 'lead');
  await p.getByRole('button', {name: 'Diagnostics, archive or delete'}).click();
  must(await p.locator('dialog.put').getByRole('button', {name: 'Let a new lead take over', exact: true}).count() === 1, 'behind the three dots of a lead stands the way to a new one');
  await p.locator('dialog.put').getByRole('button', {name: 'Close', exact: true}).click(); await p.locator('dialog.put').waitFor({state: 'detached'});
  await p.getByRole('button', {name: 'Back to the list'}).click();
  must(!await p.locator('#in .row', {has: p.getByText('The hall', {exact: true})}).count(), 'a thread is not between the other sessions of the folder');
  await p.locator('#in .boss').click();
  const named = page => page.locator('#log > .tls').getByRole('button', {name: 'Open the thread The hall'}).first();
  await named(p).waitFor();
  await p.getByRole('button', {name: /^Who works/}).click();
  await p.locator('#crew .row', {has: p.getByText('The hall', {exact: true})}).click();
  await p.locator('.ln', {hasText: 'Task'}).waitFor();
  must(await p.locator('#log').getByText('You said: sweep the hall').isVisible(), 'a coordinator shows its threads, and each opens');
  await p.getByRole('button', {name: 'Coordinator', exact: true}).click();
  await named(p).waitFor();
  must(await p.locator('.ln', {hasText: 'Report'}).count() && !await p.locator('.ln', {hasText: 'Report'}).first().isVisible(), 'a coordinator does not show the reports that it gets');
  await shot(p, 'coordinator');
  await named(p).click();
  await p.locator('main .head h2', {hasText: 'The hall'}).waitFor();
  await p.locator('main .upto').click();
  const made = p.locator('#log .th', {hasText: 'The hall'}), itsTurn = p.locator('#log > .turnline', {has: p.locator('.th', {hasText: 'The hall'})});
  await itsTurn.waitFor();
  must(!await made.isVisible(), 'an answer of a coordinator names its thread and opens it, and the steps of its turn are one line');
  await itsTurn.locator(':scope > button').click();
  await made.waitFor();
  await itsTurn.locator(':scope > button').click();
  await made.waitFor({state: 'hidden'});
  await answersBelow(p, must, shot, 'phone');
  await repliesBelow(p, must, shot, 'phone');
  await choicesBelow(p, must, shot, 'phone');
  await nothingBelow(p, must);
  await shelf();
  await client().click();
  await p.getByRole('button', {name: 'Coordinator of client'}).click();
  must(await p.getByText('only after your approval').isVisible(), 'a person starts a coordinator');
  await shot(p, 'new-coordinator');

  // What a new session in a folder begins with, chosen behind its gear.
  await shelf();
  await p.getByRole('button', {name: /^Settings of /}).click();
  await p.getByRole('combobox', {name: 'Kind of session'}).selectOption('manager');
  await p.getByRole('button', {name: 'Back to usual'}).waitFor();
  await shot(p, 'folder-start');
  await shelf();
  await client().click();
  await p.getByRole('button', {name: 'New session in client'}).click();
  must(await p.getByRole('combobox', {name: 'Kind of session'}).inputValue() === 'manager', 'a new session begins with what was chosen for the folder around it');
  must(await p.getByRole('combobox', {name: 'Kind of session'}).locator('option:checked').textContent() === 'Lead', 'and shows the stored word as Lead');
  await shelf();
  await p.getByRole('button', {name: /^Settings of /}).click();
  await p.getByRole('button', {name: 'Back to usual'}).click();
  await p.getByText('Nothing is chosen yet').waitFor();
  await home();

  await p.getByRole('button', {name: 'Settings', exact: true}).click();
  await p.locator('.it').filter({hasText: 'Instructions, skills and memory'}).getByRole('button', {name: 'Open'}).click();
  await p.getByRole('button', {name: /^colour/}).waitFor();
  await shot(p, 'notes');
  await p.getByRole('button', {name: 'Write something'}).click();
  await p.getByRole('combobox', {name: 'Kind'}).selectOption({label: 'Skill'});
  await p.getByRole('textbox', {name: 'Name'}).fill('look-twice');
  await p.getByRole('textbox', {name: 'When is this useful?'}).fill('Before you say that work is done');
  await p.getByRole('textbox', {name: 'Only for'}).fill('qwen, claude');
  await p.getByRole('textbox', {name: 'Text'}).fill('Look at your work again.');
  must(!await p.evaluate(() => document.documentElement.scrollWidth > innerWidth), 'the form for a skill fits');
  await shot(p, 'note-new');
  await p.getByRole('button', {name: 'Save'}).click();
  await p.getByRole('button', {name: /look-twice.*only qwen, claude/}).click();
  await p.getByRole('textbox', {name: 'Text'}).fill('Look at your work twice.');
  await p.getByRole('button', {name: 'Save'}).click();
  await p.getByRole('button', {name: /look-twice/}).click();
  await p.locator('summary', {hasText: 'Older versions'}).click();
  await p.getByRole('button', {name: 'Look at it'}).click();
  must(await p.getByRole('textbox', {name: 'Text'}).inputValue() === 'Look at your work again.', 'a person writes a skill, changes it and gets the older text back');
  await shot(p, 'note');
  await p.goto(phoneURL + '/#s/' + id);
  await p.getByRole('textbox', {name: 'Message'}).fill('/lo');
  await p.getByRole('button', {name: '/look-twice'}).click();
  must(await p.getByRole('textbox', {name: 'Message'}).inputValue() === '/look-twice ', 'a slash offers the skills');
  await shot(p, 'slash');
  await p.getByRole('textbox', {name: 'Message'}).fill('');
  await p.goto(phoneURL);

  // The limit of the plan: the list within half a second, the second time.
  await p.reload();
  const ms = await p.evaluate(async () => {
    while (!document.querySelector('.row[aria-current]')) await new Promise(r => requestAnimationFrame(r));
    return Math.round(performance.now());
  });
  must(ms < 500, `the list is there again after ${ms} ms`);
  must(!errors.length, 'no errors in the page' + errors.map(e => '\n  ' + e).join(''));

  const w = await (await browser.newContext({viewport: {width: 1200, height: 760}, colorScheme: 'dark'})).newPage();
  // Each sidebar folds by itself, and this device remembers it.
  await w.goto(windowURL);
  await w.getByRole('button', {name: 'Fold the folders'}).click();
  await w.reload();
  await w.locator('#list').getByRole('button', {name: new RegExp(place + ', \\d+ waiting for human$')}).waitFor();
  must(await w.locator('#side.thin').count() === 1 && !await w.locator('#sub.thin').count(), 'a folded sidebar still says that something waits, and stays folded');
  await shot(w, 'window-folded');
  await w.getByRole('button', {name: 'Unfold the folders'}).click();
  await w.goto(windowURL + '/#s/' + await w.evaluate(() => state.sessions.find(x => x.title === 'The hall').parent));
  await farBack(w, named(w));
  await answersBelow(w, must, shot, 'window');
  await repliesBelow(w, must, shot, 'window');
  await choicesBelow(w, must, shot, 'window');
  await w.goto(windowURL + '/#s/' + id);
  await w.locator('#log .u').last().waitFor(); // the first messages are further back than one page
  w.on('dialog', d => d.accept()); // from an own model to an outside one
  await choose(w, 'Claude', /^Opus/, 'low', 'Automatic');
  await w.getByRole('textbox', {name: 'Message'}).fill('and now with this');
  await w.getByRole('button', {name: 'Send'}).click();
  await w.getByText(/The new message:\s*and now with this/).waitFor();
  must(await w.evaluate(id => rowOf(id).account === computer(rowOf(id).computer).accounts[0].id, id), 'Automatic takes the first account when nobody is at work');
  await w.getByRole('textbox', {name: 'Message'}).fill('run: echo window > window.txt');
  await w.getByRole('button', {name: 'Send'}).click();
  await press(w.getByRole('button', {name: 'Approve', exact: true}));
  await w.getByText('The tool said:').last().waitFor();
  await shelf();
  await inIt(p, 'hello from the phone').click();
  await p.locator('.ln', {hasText: 'echo window >'}).filter({hasText: /^Approved/}).waitFor({state: 'attached'});
  await p.locator('#head').getByText('· low').waitFor();
  must(true, 'the window answers its own agent, and the phone sees it');
  // A kind of command, approved for the session on the phone and for good in the window.
  const tell = async text => { await w.getByRole('textbox', {name: 'Message'}).fill(text); await w.getByRole('button', {name: 'Send'}).click() };
  await tell('run: mkdir -p one && echo made-one');
  await p.getByText('commands that begin with mkdir').waitFor();
  must(!await p.getByRole('button', {name: /^Always in/}).isVisible(), 'the phone cannot approve for good');
  await shot(p, 'ask-later');
  await press(p.getByRole('button', {name: 'Approve for this session'}));
  await w.getByText(/The tool said: made-one/).waitFor();
  await tell('run: mkdir -p two && echo made-two');
  await w.getByText(/The tool said: made-two/).waitFor();
  must(true, 'the same kind of command does not ask again in the session');
  await tell('run: touch three && echo made-three');
  await w.getByRole('button', {name: /^Always in/}).click();
  await w.getByText(/The tool said: made-three/).waitFor();
  await tell('run: touch four && echo made-four');
  await w.getByText(/The tool said: made-four/).waitFor();
  must((await w.evaluate(async () => (await (await fetch('/app/status')).json()).folders.flatMap(f => Object.values(f.always || {}).flat()).join())) === 'run touch', 'a kind that is approved for good is in the rights of the folder');
  await w.getByRole('button', {name: 'Archive or delete'}).click();
  must(await w.getByRole('button', {name: 'Delete', exact: true}).isDisabled(), 'a computer that runs agents cannot delete');
  await shot(w, 'window-put-away');
  await w.getByRole('button', {name: 'Close'}).click();
  await shot(w, 'window');
  await w.getByRole('button', {name: 'Settings', exact: true}).click();
  await w.getByText('Own rules for a folder').waitFor();
  await noKeys('window', w, must);
  const card = w.locator('details').filter({hasText: 'direct'}).first();
  await card.locator('summary').first().click();
  await card.getByRole('combobox', {name: 'Claude: Push'}).selectOption({label: 'No'});
  await w.waitForFunction(() => document.querySelector('select[aria-label="Claude: Push"]')?.value === 'no');
  must(await card.getByRole('button', {name: 'Sandbox', exact: true}).getAttribute('aria-pressed') === 'false', 'the window shows a folder and changes a right');
  await card.locator('summary', {hasText: 'Per model'}).first().click();
  await card.locator('summary', {hasText: 'More models'}).first().click();
  await card.getByRole('combobox', {name: /^Claude, Opus 4\.6: may/}).selectOption({label: 'Never'});
  await card.getByText('1 differs').waitFor();
  must(true, 'one model differs from its account');
  await shot(w, 'window-folder');
  await home();
  await p.getByRole('button', {name: 'Settings', exact: true}).click();
  const far = p.locator('details').filter({hasText: 'direct'}).first();
  await far.locator('summary').first().click();
  const push = far.getByRole('combobox', {name: 'Claude: Push'});
  // The choice in the window goes to the computer and the server before it is here.
  await p.waitForFunction(() => document.querySelector('select[aria-label="Claude: Push"]')?.value === 'no');
  must(await push.locator('option:not([disabled])').count() === 1, 'a phone cannot give a right back');
  await far.getByRole('combobox', {name: 'Claude: Use the internet'}).selectOption({label: 'No'});
  await w.waitForFunction(() => document.querySelector('select[aria-label="Claude: Use the internet"]')?.value === 'no', null, {timeout: 8000}).catch(() => {});
  must(!await p.evaluate(() => document.documentElement.scrollWidth > innerWidth), 'the rights fit on the phone');
  await far.locator('summary', {hasText: 'Per model'}).first().click();
  must(await far.getByRole('combobox', {name: /^Claude, Opus 4\.6: may/}).locator('option:not([disabled])').count() === 1, 'a phone cannot let a model in');
  await far.getByRole('combobox', {name: 'Claude: may work here'}).selectOption({label: 'Ask first'});
  await p.waitForFunction(() => document.querySelector('select[aria-label="Claude: may work here"]')?.querySelector('option[value=yes]').disabled);
  must(true, 'a phone can make an account ask first, and not take that back');
  must(!await p.evaluate(() => document.documentElement.scrollWidth > innerWidth), 'the models fit on the phone');
  await shot(p, 'folder');
  await w.locator('summary', {hasText: 'Changes of the setup'}).click();
  await w.getByText(/use the internet: ask → no/).first().waitFor();
  await w.getByText(/may work here: yes → ask/).first().waitFor();
  await w.getByRole('button', {name: 'Put back'}).first().waitFor();
  must(true, 'a right that goes away on the phone is in the history of the computer');
  await w.getByRole('button', {name: 'Remove'}).nth(1).waitFor();
  await shot(w, 'window-settings');
  // Another computer from a session, and the shared files.
  await w.getByRole('button', {name: 'Off', exact: true}).click();
  await w.getByRole('button', {name: 'On', exact: true}).waitFor();
  await shot(w, 'window-far');
  await p.waitForFunction(() => state.computers.some(c => c.online && c.far)); // the app links anew to tell it, and until then the phone shares nothing with it
  await p.locator('input[type=file]').setInputFiles({name: 'list.txt', mimeType: 'text/plain', buffer: Buffer.from('from the phone')});
  await p.locator('.it', {hasText: 'list.txt'}).getByRole('link', {name: 'Save'}).waitFor();
  const [saved] = await Promise.all([p.waitForEvent('download'), p.locator('.it', {hasText: 'list.txt'}).getByRole('link', {name: 'Save'}).click()]);
  must(saved.suggestedFilename() === 'list.txt', 'a person shares a file from the phone and saves it');
  must(!await p.evaluate(() => document.documentElement.scrollWidth > innerWidth), 'the shared files fit on the phone');
  // In one go: news from a computer draws this page again, and Playwright waits
  // in between for a row that is gone by then.
  await p.evaluate(() => [...document.querySelectorAll('.it')].find(e => e.textContent.includes('list.txt')).scrollIntoView({block: 'nearest'}));
  await shot(p, 'files');
  await shelf();
  await inIt(p, 'hello from the phone').click();
  await p.getByRole('textbox', {name: 'Message'}).fill(`call: use_computer {"do":"run","computer":"${await w.evaluate(() => app.name)}","command":"echo over there","reason":"You asked for it."}`);
  await p.getByRole('button', {name: 'Send'}).click();
  // The phone made this account ask first, so the session asks to start again.
  await p.locator('.ask').getByText('May this model work here?').last().waitFor();
  await press(p.getByRole('button', {name: 'Approve', exact: true}));
  await p.locator('.ask').getByText(/May I run this on /).waitFor();
  await shot(p, 'far-ask');
  await press(p.getByRole('button', {name: 'Approve', exact: true}));
  await p.getByText(/The tool said: over there/).waitFor();
  must(true, 'a session runs a command on a computer after a yes on the phone');
  await w.getByRole('combobox', {name: 'Kind of account'}).selectOption({label: 'Local models'});
  await w.getByRole('textbox', {name: 'Address'}).waitFor();
  await shot(w, 'window-own');

  const mine = linked + '/.workmate/';
  fs.mkdirSync(mine + 'skills/count-lines', {recursive: true});
  fs.writeFileSync(mine + 'skills/count-lines/SKILL.md', '---\nname: count-lines\ndescription: When you want to know how long a file is\nmodels: qwen, claude\n---\nRun count.sh with the file.\n');
  fs.writeFileSync(mine + 'skills/count-lines/count.sh', 'wc -l "$1"\n');
  fs.writeFileSync(mine + 'memory/colour.md', fs.readFileSync(mine + 'memory/colour.md', 'utf8').replace('blue', 'green'));
  await w.goto(windowURL + '/#notes');
  const skill = w.locator('.ask').filter({hasText: 'count-lines'}), memory = w.locator('.ask').filter({hasText: 'it is green'});
  await skill.waitFor(); await memory.waitFor();
  must((await skill.textContent()).includes('wc -l'), 'a new skill in a file waits in the window, with its script');
  await shot(w, 'window-files');
  await w.setViewportSize({width: 390, height: 760});
  must(!await w.evaluate(() => document.documentElement.scrollWidth > innerWidth), 'a changed file fits in a narrow window');
  await shot(w, 'window-files-narrow');
  await skill.getByRole('button', {name: 'Keep'}).click();
  await skill.waitFor({state: 'detached'});
  await memory.getByRole('button', {name: 'Put back'}).click();
  await memory.waitFor({state: 'detached'});
  must(fs.readFileSync(mine + 'memory/colour.md', 'utf8').includes('blue'), 'a change that is not wanted goes back');
  await p.goto(phoneURL + '/#notes');
  await p.getByRole('button', {name: /count-lines.*only qwen, claude/}).click();
  await p.locator('summary', {hasText: 'count.sh'}).click();
  await p.getByText('wc -l').waitFor();
  must(!await p.evaluate(() => document.documentElement.scrollWidth > innerWidth), 'the phone shows a kept skill with its script');
  await shot(p, 'note-files');

  // Five folders in each other, with enough beside them that the column scrolls.
  let deep = linked;
  for (const name of LAYERS) {
    for (let i = 10; i < 40; i++) fs.mkdirSync(`${deep}/a-${i}`, {recursive: true});
    deep += '/' + name; fs.mkdirSync(deep);
  }
  await p.goto(phoneURL); await folderOf(p, place).first().waitFor();
  await climbs(p, place, false);
  must(true, 'on a phone back and forward follow the folders, each at its place, and the arrow goes up to the list');
  await w.setViewportSize({width: 1200, height: 760}); await w.goto(windowURL + '/#s/' + id); await w.locator('#log .u').last().waitFor();
  await climbs(w, place, true);
  must(true, 'in the window too, and the conversation stays with what was typed');
  await shot(w, 'window-layers');

  // Without a folder: what a person typed on the phone stays while the window of the computer
  // switches it on and off. Nothing starts here.
  await p.goto(phoneURL + '/#new/' + await p.evaluate(() => state.computers.find(c => c.online).id));
  const typed = p.getByRole('textbox', {name: 'Message'}), start = p.getByRole('button', {name: 'Start', exact: true}), notOn = p.getByText('This is not switched on yet');
  const lets = which => w.evaluate(async which => { const x = await call('GET', '/app/status'); if (which) await call('POST', '/app/mode', {mode: 'ask', direct: x.opening || {}}); await call('POST', '/app/apart', {accounts: which ? [x.accounts[0].id] : []}) }, which);
  await notOn.waitFor(); await typed.fill('look why it is slow'); await typed.focus();
  must(await start.isDisabled(), 'without a folder nothing starts until a person at that computer switches it on');
  await lets(true); await notOn.waitFor({state: 'detached'}); await p.getByText('It gets a new, empty folder on').waitFor();
  must(await typed.inputValue() === 'look why it is slow' && await start.isEnabled(), 'what was typed stays while it goes on');
  await shot(p, 'new-without-folder');
  await lets(false); await notOn.waitFor();
  must(await typed.inputValue() === 'look why it is slow' && await start.isDisabled(), 'and while it goes off');
  // A session in a repository of the made-up GitHub. The phone presses, and closes the page
  // while it is on its way. The window opens the same start, and goes to its session.
  const begin = async (page, how) => { await page.getByRole('combobox', {name: 'Folder', exact: true}).waitFor(); await page.getByRole('button', {name: 'From GitHub'}).click(); await page.getByRole('button', {name: how}).click() };
  const root = await p.evaluate(at => spotAt('new', state.computers.find(c => c.online).id, at), linked), hold = `${web}/someone/tides.wait`;
  await p.evaluate(at => { localStorage.removeItem('draft/new'); localStorage.removeItem('meant'); go(''); go(at) }, root);
  await begin(p, 'Choose someone/tides'); await p.locator('.hub').getByText('linked at once').waitFor(); await shot(p, 'new-from-github');
  await typed.fill('hello from the tides'); fs.writeFileSync(hold, '');
  await p.getByRole('button', {name: 'Get it and start', exact: true}).click();
  await p.waitForFunction(() => location.hash.startsWith('#g/')); const start1 = await p.evaluate(() => location.hash);
  await p.getByText('You can leave this page.').waitFor(); await shot(p, 'on-its-way'); await p.close();
  await w.goto(windowURL + '/' + start1); await w.locator('.hub').getByText('Getting someone/tides').waitFor();
  must(await w.getByRole('textbox', {name: 'Message'}).inputValue() === 'hello from the tides' && !fs.existsSync(linked + '/tides'), 'a start that waits for its repository shows on another device too, with its task');
  await w.reload(); await w.locator('.hub').getByText('Getting someone/tides').waitFor(); await shot(w, 'window-on-its-way'); fs.rmSync(hold);
  await w.waitForFunction(id => location.hash === '#s/' + id, start1.slice(3), {timeout: 60000});
  await w.getByText('You said: hello from the tides', {exact: true}).waitFor();
  must(fs.readFileSync(linked + '/tides/is.txt', 'utf8') === 'someone/tides', 'and the session starts in it by itself, also when the page that began it is closed');
  // A new one, from the window.
  await w.evaluate(at => go(at), root); await begin(w, 'New repository'); await w.getByRole('textbox', {name: 'Name', exact: true}).fill('price list');
  await w.getByRole('textbox', {name: 'Message'}).fill('hello from the prices'); await w.getByRole('button', {name: 'Create and start', exact: true}).click();
  await w.waitForFunction(() => location.hash.startsWith('#g/') || location.hash.startsWith('#s/')); await w.waitForFunction(() => location.hash.startsWith('#s/'), null, {timeout: 60000});
  await w.getByText('You said: hello from the prices', {exact: true}).waitFor();
  must(fs.existsSync(`${web}/someone/price-list.git`) && fs.existsSync(linked + '/price-list/.git'), 'a new repository is on the made-up GitHub and in its folder, with a session');
  // In a folder that is not linked, the window asks first, and opens only the new one.
  const apart = linked + '/client'; await w.evaluate(at => call('POST', '/app/folder/change', {folder: at, what: 'local', to: 'yes'}), apart);
  await w.waitForFunction(at => rightsOf(computer(me.id), at)?.local, apart);
  await w.evaluate(at => go(spotAt('new', me.id, at)), apart); await begin(w, 'New repository'); await w.getByRole('textbox', {name: 'Name', exact: true}).fill('open-one');
  await w.getByRole('textbox', {name: 'Message'}).fill('hello from the open one'); await w.getByRole('button', {name: 'Create and start', exact: true}).click();
  await w.getByText('Link only this new folder?').waitFor(); await w.getByText('client/open-one will be, to github.com/someone/open-one.').waitFor(); await shot(w, 'window-link-only-this');
  must(!fs.existsSync(apart + '/open-one') && !fs.existsSync(`${web}/someone/open-one.git`), 'before the yes nothing is made in a folder that is not linked');
  await w.getByRole('button', {name: 'Link this one and start'}).click(); await w.waitForFunction(() => location.hash.startsWith('#s/'), null, {timeout: 60000});
  await w.getByText('You said: hello from the open one', {exact: true}).waitFor();
  must(await w.evaluate(at => { const f = p => rightsOf(computer(me.id), p); return f(at).local && f(at + '/open-one').onlyFor === 'someone/open-one' && !f(at + '/open-one').local }, apart), 'after it only the new folder is linked, and to that repository alone');
  // A folder with a session in it gets another name, while the phone has it open.
  const q = await phone.newPage(); await q.goto(phoneURL); await q.waitForFunction(() => loaded && state.computers.some(c => c.online));
  await renames(w, q, linked, shot, async at => {
    const id = await w.evaluate(async folder => { const c = computer(me.id), a = allowedIn(c, folder).accounts[0]; return (await call('POST', '/api/sessions', {computer: c.id, folder, account: a.id, model: a.models[0].id, place: 'direct', text: 'hello from the orchard'})).id }, at);
    const ends = () => w.waitForFunction(id => state.sessions.find(s => s.id === id)?.state === 'idle', id, {timeout: 60000});
    await w.evaluate(id => go('s/' + id), id);
    // The phone made this account ask first in the folder around it, above, so the new session does. The yes counts for the whole session.
    await w.locator('.ask').getByText('May this model work here?').waitFor({timeout: 60000}); await press(w.getByRole('button', {name: 'Approve', exact: true}));
    await w.getByText('You said: hello from the orchard', {exact: true}).waitFor({timeout: 60000}); await ends(); must(true, 'a session starts in a folder that will get another name, after the yes that its account needs there');
    return async now => {
      await w.evaluate(id => go('s/' + id), id); await w.getByRole('textbox', {name: 'Message'}).fill('hello from the kitchen garden'); await w.getByRole('button', {name: 'Send', exact: true}).click();
      // In front of that message it hears where its folder is now, and the made-up model says all of it again.
      await w.waitForFunction(now => { const said = [...document.querySelectorAll('#log *')].map(e => e.textContent).filter(t => t.startsWith('You said: The user gave the folder of this session another name or place.')); return said.some(t => t.includes('it is ' + now + ' now') && t.trim().endsWith('hello from the kitchen garden')) }, now, {timeout: 60000}); await ends();
      must(await w.evaluate(([id, now]) => plain(state.sessions.find(s => s.id === id).folder) === plain(now), [id, now]), 'a session in it goes on at the new place, and hears of it');
    };
  });
  await moves(w, linked, shot);
  await renamesOnPhone(q, linked, shot, what => fetch(appURL + '/' + what));
  await browser.close();
})().catch(e => { console.error('✗ ' + e.message); process.exit(1) });
