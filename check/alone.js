// Goes through a Workmate that works alone as somebody who never had it: from the first
// question to an answer of the agent, and later deletes that session. The page may ask
// nothing of any other place.
const {chromium} = require('playwright');
const [, , url, id] = process.argv, shots = process.env.SHOTS;
const must = (ok, what) => { if (!ok) throw new Error(what); console.log('✓ ' + what) };

(async () => {
  const browser = await chromium.launch(), context = await browser.newContext({viewport: {width: 1100, height: 780}}), p = await context.newPage(), errors = [], elsewhere = [];
  context.setDefaultTimeout(30000);
  p.on('pageerror', e => errors.push(e.message));
  p.on('request', r => { if (/^(https?|wss?):/.test(r.url()) && !r.url().startsWith(url + '/')) elsewhere.push(r.url()) });
  const shot = async (p, what) => { if (shots) await p.screenshot({path: `${shots}/alone-${what}.png`}) };
  const title = name => p.getByRole('heading', {name, exact: true}).waitFor(), press = name => p.getByRole('button', {name, exact: true}).click();
  const box = p.getByRole('textbox', {name: 'Message'}), answers = async (text, ask) => { // a yes to each question, until the answer is there
    const got = p.locator('#log').getByText(text).last(), yes = p.getByRole('button', {name: 'Approve', exact: true}); let asked = 0;
    for (const end = Date.now() + 60000; !await got.isVisible(); await p.waitForTimeout(100)) {
      if (Date.now() > end) throw new Error('waited in vain: ' + text);
      if (await yes.first().isVisible()) { asked++; await yes.first().click(); await p.waitForTimeout(500) }
    }
    must(!!asked === ask, `${ask ? 'after a question' : 'without a question'} the agent answers: ${text}`);
  };
  try {
    if (id) {
      await p.goto(url + '/#s/' + id);
      await p.locator('#log .u', {hasText: 'echo alone'}).first().waitFor();
      must(true, 'after a new start the conversation is there');
      p.on('dialog', d => d.accept());
      await press('Diagnostics, archive or delete');
      await p.getByRole('dialog').getByRole('button', {name: 'Delete', exact: true}).click();
      await p.waitForFunction(id => !state.sessions.some(s => s.id === id), id);
      must(true, 'the window deletes it');
    } else {
      await p.goto(url);
      await title('Where do you want to work?'); await shot(p, 'where'); await press('Work here');
      await title('Where is your work?'); await press('Choose folder');
      await title('Who does the work?'); await shot(p, 'account'); await p.getByRole('button', {name: /^(Done|Later, in Settings)$/}).click();
      await p.getByRole('button', {name: 'New session', exact: true}).first().click();
      await box.fill('run: echo alone > alone.txt && echo it-ran'); await shot(p, 'new'); await press('Start');
      await answers(/The tool said: it-ran/, true); await shot(p, 'answer');
      must(true, 'from the first question to an answer');
      await box.fill('hello there'); await press('Send'); await answers(/You said: hello there/, false);
      await require('./files.js')(p, must, shot);
      must(!/Tailscale|undefined/.test(await p.evaluate(() => document.body.innerText)), 'nothing on the page is about a network');
    }
    must(!errors.length, 'no errors in the page ' + errors.join('; '));
    must(!elsewhere.length, 'the page asks nothing of another place ' + elsewhere.join(' '));
  } catch (e) { await shot(p, 'wrong'); throw e }
  await browser.close();
})().catch(e => { console.error(e); process.exit(1) });
