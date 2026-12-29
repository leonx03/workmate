// The part of a person in TestKeyChange: on a phone and in the window, at the same time. It
// prints all that the pages had in them, a line with --, and then what it saw. What a person
// types comes in by lines, because others can see arguments.
const {chromium, devices} = require('playwright');
const [, , part, phoneURL, windowURL, consoleURL] = process.argv, shots = process.env.SHOTS, said = [], had = [];
const must = (ok, what) => { if (!ok) throw new Error(what); said.push('✓ ' + what) };

(async () => {
  let typed = ''; for await (const x of process.stdin) typed += x;
  const [word, made, old] = typed.trim().split('\n');
  const browser = await chromium.launch(process.env.CHANNEL ? {channel: process.env.CHANNEL} : {}), errors = [];
  const open = async (name, url, look) => {
    const context = await browser.newContext(look), p = await context.newPage();
    p.setDefaultTimeout(60000);
    p.on('pageerror', e => errors.push(name + ': ' + e.message));
    p.on('console', m => { had.push(m.text()); if (m.type() === 'error') errors.push(name + ': ' + m.text()) });
    await p.goto(url + '/');
    return p;
  };
  const phone = await open('phone', phoneURL, {...devices['Pixel 7'], colorScheme: 'dark'}), win = await open('window', windowURL, {viewport: {width: 1100, height: 780}});
  // All that a page has, or keeps for later. A field gives what was typed only as a value.
  const look = async what => { for (const [name, p] of [['phone', phone], ['window', win]]) {
    had.push(await p.evaluate(() => [location.href, document.title, document.documentElement.outerHTML, JSON.stringify({...localStorage}), JSON.stringify({...sessionStorage}), ...[...document.querySelectorAll('input,textarea')].map(f => f.value)].join('\n')));
    if (shots) await p.screenshot({path: `${shots}/keychange-${what}-${name}.png`, fullPage: true});
  } };
  const box = (p, name) => p.getByRole('group', {name, exact: true}), press = (p, name) => p.getByRole('button', {name, exact: true}).click();
  // No keeper starts while an agent works directly on that computer, and that is a rule. A session
  // that asked still answers to what it heard, so whoever says yes waits until the list shows that
  // all of them are ready.
  const begins = async button => {
    await phone.waitForFunction(() => state.sessions.length > 0 && state.sessions.every(s => !['running', 'asking'].includes(s.state)), null, {timeout: 60000}).catch(() => { throw new Error('a session is still at work after a minute') });
    await button.click();
  };
  const button = name => win.getByRole('button', {name, exact: true});
  // What follows a yes that starts the keeper, on both pages. A no of Workmate ends the check at
  // once, with its reason: nothing here presses again.
  const follows = async name => {
    const no = win.locator('.wrong').first();
    await box(win, name).or(no).first().waitFor();
    if (await no.isVisible()) { await look('refused'); throw new Error('Workmate said no: ' + await no.textContent()) }
    await box(phone, name).waitFor();
  };

  await ({asked, hand})[part]();
  // A wrong password is the one answer that may be an error in the console.
  const other = errors.filter(e => !/status of 4(00|03|09)/.test(e));
  must(!other.length, 'no errors in the pages ' + other.join('; '));
  await browser.close();

  // A session asks, and Workmate makes and revokes the keys.
  async function asked() {
    // Both see it without being told where. The first column has a row for it.
    for (const p of [phone, win]) { await p.locator('[data-k=keys]').first().click(); await box(p, 'Change a key?').waitFor() }
    must(await phone.locator('.said b').count() === 0 && (await phone.locator('.said').first().textContent()).includes('<b>Please</b>'), 'what the thread wrote is only text');
    await phone.getByLabel('Service', {exact: true}).selectOption({label: 'Cloudflare'});
    await phone.getByText('Go to the Workmate window of').waitFor();
    must(await phone.locator('input[type=password]').count() === 0, 'the phone has no field for a key or a password, and says where it is');
    await look('asked');

    await win.getByLabel('Service', {exact: true}).selectOption({label: 'Cloudflare'});
    await win.getByLabel('Link of its item in 1Password', {exact: true}).fill('https://start.1password.com/open/i?a=x&v=bbbbbbbbbbbbbbbbbbbbbbbbbb&i=cccccccccccccccccccccccccc&h=example.1password.com');
    await win.getByLabel('Name of the old key, if you know it', {exact: true}).fill('website-2025');
    await win.getByLabel('Password of this sign-in', {exact: true}).fill('not the password');
    await press(win, 'Start');
    await win.getByRole('alert').first().waitFor();
    must(await win.getByLabel('Password of this sign-in', {exact: true}).inputValue() === '', 'with a wrong password nothing begins, and the field is empty: ' + await win.getByRole('alert').first().textContent());
    await win.getByLabel('Password of this sign-in', {exact: true}).fill(word);
    await begins(button('Start'));

    // Two keys have that name.
    await phone.getByText('More than one key fits').first().waitFor();
    await look('which');
    must(await phone.locator('.opt').count() === 2 && await phone.locator('.opt[aria-pressed=true]').count() === 0, 'the phone shows both keys, and none is chosen');
    await phone.locator('.opt').first().click();
    await press(phone, 'Replace this key');
    must(true, 'the phone chooses');

    for (const p of [phone, win]) await box(p, 'Revoke the old key?').waitFor();
    await look('revoke');
    must(/website-2025/.test(await phone.locator('.ask').textContent()) && await phone.getByRole('button', {name: 'Revoke the old key', exact: true}).count() === 0, 'the phone shows which key, and only the window can say yes with the password');
    const yes = button('Revoke the old key');
    must(!await win.getByRole('checkbox').isChecked() && await yes.isDisabled(), 'nothing is chosen beforehand');
    await win.getByLabel('Password of this sign-in', {exact: true}).fill(word);
    await win.getByRole('checkbox').check();
    await begins(yes);
    await follows('How it ended');
    await look('over');
    for (const [name, p] of [['phone', phone], ['window', win]]) {
      const text = await p.evaluate(() => document.documentElement.outerHTML + JSON.stringify({...localStorage}) + JSON.stringify({...sessionStorage}) + location.href);
      must(!/website-2025|0123456789abcdef/.test(text), `${name}: the name and the number of the old key left the page`);
      must(/revoked, and the service has it no more/.test(await box(p, 'How it ended').textContent()), `${name}: it says how it ended`);
    }
  }
  // A person begins it, at a service where only they can make and revoke a key.
  async function hand() {
    for (const p of [phone, win]) { await p.goto(p.url().replace(/#.*/, '') + '#keys'); await p.getByRole('button', {name: 'Change a key', exact: true}).waitFor() }
    await press(win, 'Change a key');
    await win.getByLabel('Service', {exact: true}).selectOption({label: 'Anthropic'});
    await win.getByLabel('The new key', {exact: true}).fill(made);
    await win.getByLabel('Password of this sign-in', {exact: true}).fill(word);
    await begins(button('Start'));
    await box(win, 'The old key, step by step').waitFor();
    await phone.locator('main .row', {hasText: 'Key for Anthropic'}).click();
    await box(phone, 'The old key, step by step').waitFor();
    await look('hand');
    must(await phone.locator('input').count() === 0 && /do not revoke it yet/.test(await phone.locator('.ask').textContent()), 'the page says to give the old key first, and not to revoke it yet; the phone has no field for it');
    await win.getByLabel('The old key', {exact: true}).fill(old);
    await win.getByLabel('Password of this sign-in', {exact: true}).fill(word);
    await begins(button('Try the old key'));
    await follows('Now revoke the old key at Anthropic');
    await look('hand-now');
    must(true, 'the keeper saw the old key work, and only then the page says to revoke it');
    // Who says it too early hears that the service still took it.
    await press(phone, 'It is revoked, look now');
    await phone.getByRole('button', {name: 'It is revoked, look now', exact: true, disabled: false}).waitFor();
    must(/the service still took it/.test(await phone.locator('.ask').textContent()), 'before it is revoked it does not end, and says why');
    await fetch(consoleURL, {method: 'POST'});
    await press(phone, 'It is revoked, look now');
    for (const p of [phone, win]) await box(p, 'How it ended').waitFor();
    await look('hand-over');
    for (const p of [phone, win]) must(/the old one is revoked/.test(await box(p, 'How it ended').textContent()), 'the old key was seen to go, and the end says that it is revoked');
  }
})().then(() => end(0), e => { console.error(e); end(1) });
function end(code) { process.stdout.write(had.join('\n') + '\n--\n' + said.join('\n') + '\n', () => process.exit(code)) }
