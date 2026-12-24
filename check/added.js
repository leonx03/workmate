// Starts a session with files, and adds more to it: on a phone, and in the
// window of the app.
const {chromium, devices} = require('playwright');
const [, , phoneURL, windowURL] = process.argv, shots = process.env.SHOTS;
const must = (ok, what) => { if (!ok) throw new Error(what); console.log('✓ ' + what) };

(async () => {
  const browser = await chromium.launch(process.env.CHANNEL ? {channel: process.env.CHANNEL} : {});
  for (const [name, url, look] of [['phone', phoneURL, {...devices['Pixel 7'], colorScheme: 'dark'}], ['window', windowURL, {viewport: {width: 1100, height: 780}}]]) {
    const context = await browser.newContext(look), p = await context.newPage(), errors = [];
    context.setDefaultTimeout(30000);
    p.on('pageerror', e => errors.push(e.message));
    p.on('console', m => m.type() === 'error' && errors.push(m.text()));
    const shot = async (p, what) => { if (shots) await p.screenshot({path: `${shots}/${name}-${what}.png`}) };
    await p.goto(url + '/#new');
    await p.getByRole('button', {name: /Choose a model/}).click();
    const local = p.getByRole('dialog').locator('summary', {hasText: 'Local'}); // open already if it is the only one
    if (!await local.evaluate(s => s.parentElement.open)) await local.click();
    await p.getByRole('dialog').getByRole('button', {name: 'own-model'}).click();
    await p.getByRole('textbox', {name: 'Message'}).fill('look at this, from the ' + name);
    const chosen = p.waitForEvent('filechooser');
    await p.getByRole('button', {name: 'Add files'}).click();
    await (await chosen).setFiles({name: 'first.txt', mimeType: 'text/plain', buffer: Buffer.from('plum')});
    await shot(p, 'new');
    await p.getByRole('button', {name: 'Start', exact: true}).click();
    await p.locator('#log .u', {hasText: 'first.txt'}).waitFor();
    await p.getByText(/You said: [^]*The user added these files/).first().waitFor();
    must(true, `${name}: a session starts with a file, and the agent hears where it is`);
    await require('./files.js')(p, must, shot);
    must(!errors.length, `${name}: no errors in the page ${errors.join('; ')}`);
    await context.close();
  }
  await browser.close();
})().catch(e => { console.error(e); process.exit(1) });
