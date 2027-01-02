// A person on a phone approves the use of the desktop, watches it live and in
// full screen, and stops it. With "wide" they let the session use the computer instead, and with
// "card" they approve one step that waits for a yes, in full screen, and skip the next one.
const {chromium, devices} = require('playwright');
const {press} = require('./press');
const [, , at, id, both, how] = process.argv, wide = how === 'wide', must = (ok, what) => { if (!ok) throw new Error('not so: ' + what); console.log('✓ ' + what) };
(async () => {
  const browser = await chromium.launch(), context = await browser.newContext({...devices['Pixel 7'], viewport: {width: 390, height: 780}}), p = await context.newPage(), errors = [];
  p.setDefaultTimeout(15000); p.on('pageerror', e => errors.push(e.message));
  const say = async text => { await p.getByLabel('Message').fill(text); await p.getByRole('button', {name: 'Send'}).click() };
  await p.goto(at + '/#s/' + id);
  await p.locator('.now', {hasText: 'Ready'}).waitFor();
  if (wide) {
    const row = 'Let this session use the computer', ended = () => p.evaluate(async id => (await (await fetch(`/api/sessions/${id}/events`)).json()).events.findLast(e => e.kind === 'done')?.seq || 0, id);
    // asked says how many questions the page has from after step n, once it has all steps.
    const asked = async n => { const last = await ended(); await p.waitForFunction(last => ses.last >= last, last); return p.evaluate(n => [...ses.asks.values()].filter(d => d.seq > n).length, n) };
    const over = async n => { for (let i = 0; await ended() <= n; i++) { if (i > 300) throw new Error('the turn does not end'); await p.waitForTimeout(100) } await p.locator('.now', {hasText: 'Ready'}).waitFor() };
    await p.getByText('direct · auto').waitFor();
    await p.getByRole('button', {name: 'Diagnostics, archive or delete'}).click();
    await p.getByRole('button', {name: row + '…'}).click();
    await p.getByRole('button', {name: row, exact: true}).click();
    await p.locator('dialog[open]').waitFor({state: 'detached'});
    await p.locator('.uses').getByText('May use pc').waitFor();
    must(true, 'a person lets the session use the computer before it asks');
    for (let i = 1; i <= 2; i++) {
      const n = await ended();
      await say(both); await over(n);
      const more = await asked(n); must(!more, `turn ${i} asks nothing` + (more ? `, but there are ${more} questions` : ''));
      must(await p.locator('.uses').getByText('May use pc').isVisible(), 'and the page still says that it may');
    }
    await p.getByRole('button', {name: 'Take back'}).click();
    await p.locator('.uses').waitFor({state: 'detached'});
    const n = await ended();
    await say(both);
    await p.locator('.ask').getByText('May I work in Text Editor on pc?').waitFor();
    must(await asked(n) === 1, 'once it is taken back it asks again');
    await press(p.locator('.ask').getByRole('button', {name: row + '…'}));
    await p.locator('.ask').getByRole('button', {name: row, exact: true}).click();
    await p.getByText('May use pc until the session ends').waitFor();
    await over(n);
    must(await p.getByRole('button', {name: 'Take back'}).isVisible(), 'the same yes under the question counts too, and stays');
    must(!errors.length, 'no errors in the page' + errors.join());
    return browser.close();
  }
  if (how === 'card') {
    const title = p.locator('.desk > b'), high = () => p.locator('.desk img').evaluate(i => i.naturalHeight), key = name => p.locator('.desk').getByRole('button', {name, exact: true});
    await say(both);
    await press(p.locator('.ask').getByRole('button', {name: 'Approve for 10 minutes'}));
    await title.getByText('Press Enter in Text Editor?').waitFor(); await p.waitForFunction(() => { const i = document.querySelector('.desk img'); return i && !i.hidden && i.complete && i.naturalHeight > 400 });
    await p.locator('.now', {hasText: 'Waits for you'}).waitFor();
    await p.getByRole('button', {name: 'Full screen'}).click(); await p.locator('.cmp').waitFor({state: 'hidden'});
    const before = await high(); // the picture is higher by one line after each step
    await p.waitForTimeout(1500);
    must(await high() === before && await key('Approve this step').isVisible(), 'Enter waits for a yes on the phone, with the picture, and nothing is pressed');
    await key('Approve this step').click();
    await title.getByText('Type this in Text Editor?').waitFor(); await p.waitForFunction(n => document.querySelector('.desk img').naturalHeight === n, before + 1);
    must((await p.locator('.desk pre').innerText()).replace(/\s+/g, ' ') === 'one↵ two', 'after the yes that one step is done, and the text of the next one stands there in whole');
    await key('Skip this step').click();
    await title.waitFor({state: 'detached'}); await p.locator('.now', {hasText: 'Ready'}).waitFor();
    must(!errors.length, 'no errors in the page' + errors.join());
    return browser.close();
  }
  await say(both);
  await p.locator('.ask').getByText('May I work in Text Editor on pc?').waitFor();
  await press(p.getByRole('button', {name: '30 minutes', exact: true}));
  await p.getByRole('button', {name: 'Approve for 30 minutes'}).click();
  await p.locator('.ln', {hasText: 'Text Editor, 30 minutes'}).waitFor();
  must(await p.locator('.ln', {hasText: 'Text Editor, 30 minutes'}).count() === 1, 'a person approves a program for 30 minutes');
  await p.waitForFunction(() => { const i = document.querySelector('.desk img'); return i && !i.hidden && i.complete && i.naturalWidth === 640 });
  await p.locator('.desk > b', {hasText: 'Fill in the name'}).waitFor();
  must(await p.locator('.uses').getByText(/Works in Text Editor on pc · (29|30) minutes left/).isVisible(), 'the live picture, the program and the time show');
  await p.getByRole('button', {name: 'Full screen'}).click();
  await p.locator('.cmp').waitFor({state: 'hidden'});
  must(await p.locator('.desk img').evaluate(i => { const r = i.getBoundingClientRect(); return r.width === innerWidth && r.bottom <= innerHeight + 1 }), 'it fills the phone');
  await p.getByRole('button', {name: 'Back', exact: true}).click();
  await p.locator('.cmp').waitFor();
  await p.getByRole('button', {name: 'Full screen'}).click();
  await p.locator('.cmp').waitFor({state: 'hidden'});
  const from = Date.now();
  await p.getByRole('button', {name: 'Stop using the desktop'}).click();
  await p.getByText('The use of the desktop was stopped').waitFor();
  must(Date.now() - from < 2000, `Stop works from full screen, after ${Date.now() - from} ms`);
  await p.locator('.cmp').waitFor();
  must(await p.locator('.ln', {hasText: 'Text Editor, 30 minutes'}).isVisible(), 'afterwards the page still says which program was approved, and for how long');
  must(await p.evaluate(async id => (await fetch(`/api/sessions/${id}/screen`)).status, id) === 404, 'and the picture is gone');
  must(!await p.evaluate(() => Object.values(localStorage).join().includes('data:image')), 'no picture stays on the phone');
  must(!errors.length, 'no errors in the page' + errors.join());
  await browser.close();
})().catch(e => { console.error(e.message); process.exit(1) });
