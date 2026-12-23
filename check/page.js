// Opens the page as a person would: on a phone, and in the app's window.
const {chromium, devices} = require('playwright');
const [, , phoneURL, windowURL, waitingURL, id] = process.argv;
const shots = process.env.SHOTS;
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

  await p.goto(waitingURL);
  await p.getByText('Almost there').waitFor();
  must(await p.getByRole('button', {name: 'New session'}).isDisabled(), 'a device that waits sees only that');
  await shot(p, 'waiting');
  errors.length = 0; // the refusals above are meant to be
  await p.goto(phoneURL);
  await p.getByText('hello from the phone').waitFor();
  must(true, 'the list shows the session');
  await shot(p, 'list');
  await p.getByRole('button', {name: /hello from the phone/}).click();
  await p.getByText('You said: still there?').waitFor();
  must(true, 'the session shows its steps');

  await p.getByRole('combobox', {name: 'Model'}).selectOption({label: 'My server · own-model'});
  await p.getByRole('textbox', {name: 'Message'}).fill('go on with this');
  await p.getByRole('button', {name: 'Send'}).click();
  await p.getByText(/The new message:\s+go on with this/).waitFor();
  await p.locator('#head').getByText('My server · own-model').waitFor();
  must(true, 'a person changes the model in the session');
  await p.getByRole('textbox', {name: 'Message'}).fill('run: echo page > page.txt');
  await p.getByRole('button', {name: 'Send'}).click();
  await p.getByText('May I use Bash?').waitFor();
  await shot(p, 'ask');
  await p.getByRole('button', {name: 'Approve'}).click();
  await p.getByText(/Approved: Bash echo page/).waitFor();
  await p.getByText('The tool said:').last().waitFor();
  must(true, 'a request is approved with one tap');
  await p.waitForFunction(() => /Done in/.test(document.querySelector('#log').lastElementChild.previousElementSibling?.textContent));
  await shot(p, 'session');
  const wide = await p.evaluate(() => document.documentElement.scrollWidth > innerWidth);
  must(!wide, 'nothing is wider than the phone');
  must(await p.getByRole('combobox', {name: 'Effort'}).count() === 0, 'a model without levels shows none');
  await p.getByRole('combobox', {name: 'Model'}).selectOption({label: await p.getByRole('option', {name: /^Claude · Opus/}).first().textContent()});
  await p.getByRole('combobox', {name: 'Effort'}).selectOption('low');
  must(!await p.evaluate(() => document.documentElement.scrollWidth > innerWidth), 'the choice of effort fits too');
  await shot(p, 'effort');

  await p.goBack();
  await p.getByRole('button', {name: 'Settings'}).click();
  await p.getByText('Linked devices').waitFor();
  must(await p.getByText('Seat 2', {exact: true}).isVisible(), 'the phone shows the accounts of a computer');
  await shot(p, 'settings');
  await p.goBack();
  await p.getByRole('button', {name: 'New session'}).click();
  must(await p.getByRole('combobox', {name: 'Model'}).inputValue() !== '', 'the last choice of a model stands ready');
  await shot(p, 'new');
  await p.goBack();

  // The limit of the plan: the list within half a second, the second time.
  await p.reload();
  const ms = await p.evaluate(async () => {
    while (!document.querySelector('.row[aria-current]')) await new Promise(r => requestAnimationFrame(r));
    return Math.round(performance.now());
  });
  must(ms < 500, `the list is there again after ${ms} ms`);
  must(!errors.length, 'no errors in the page' + errors.map(e => '\n  ' + e).join(''));

  const w = await (await browser.newContext({viewport: {width: 1100, height: 760}, colorScheme: 'dark'})).newPage();
  await w.goto(windowURL + '/#s/' + id);
  await w.getByText('You said: still there?', {exact: true}).waitFor();
  w.on('dialog', d => d.accept()); // from an own model to an outside one
  await w.getByRole('combobox', {name: 'Model'}).selectOption({index: 1});
  await w.getByRole('combobox', {name: 'Effort'}).selectOption('low');
  await w.getByRole('textbox', {name: 'Message'}).fill('and now with this');
  await w.getByRole('button', {name: 'Send'}).click();
  await w.getByText(/The new message:\s+and now with this/).waitFor();
  await w.getByRole('textbox', {name: 'Message'}).fill('run: echo window > window.txt');
  await w.getByRole('button', {name: 'Send'}).click();
  await w.getByRole('button', {name: 'Approve'}).click();
  await w.getByText('The tool said:').last().waitFor();
  await p.getByRole('button', {name: /hello from the phone/}).click();
  await p.getByText(/Approved: Bash echo window/).waitFor();
  await p.locator('#head').getByText('· low').waitFor();
  must(true, 'the window answers its own agent, and the phone sees it');
  await shot(w, 'window');
  await w.getByRole('button', {name: 'Settings'}).click();
  await w.getByText('Test folder').waitFor();
  await w.getByRole('button', {name: 'Remove'}).nth(1).waitFor();
  await shot(w, 'window-settings');
  await w.getByRole('combobox', {name: 'Kind of account'}).selectOption({label: 'Own models'});
  await w.getByRole('textbox', {name: 'Address'}).waitFor();
  await shot(w, 'window-own');
  await browser.close();
})().catch(e => { console.error('✗ ' + e.message); process.exit(1) });
