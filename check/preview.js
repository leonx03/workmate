// Opens pages of an agent in Workmate, on a phone, and looks what they reach.
const {chromium, devices} = require('playwright');
const at = process.argv[2], must = (ok, what) => { if (!ok) throw new Error('not so: ' + what); console.log('✓ ' + what) };
(async () => {
  const browser = await chromium.launch(), context = await browser.newContext(devices['Pixel 7']), p = await context.newPage(), errors = [], told = [];
  p.on('console', m => told.push(m.text()));
  p.setDefaultTimeout(15000); p.on('pageerror', e => errors.push(e.message));
  p.on('dialog', d => { errors.push('it shows a dialog'); d.dismiss() });
  await p.goto(at + '/#settings');
  const open = async name => {
    await p.locator('.it', {hasText: name}).getByRole('button', {name: 'Open', exact: true}).click();
    await p.locator('#pre iframe').waitFor();
  };
  await open('bad.html');
  const out = p.frameLocator('#pre iframe').locator('#out');
  await out.filter({hasText: 'finished'}).waitFor().catch(async e => { throw new Error('the page does not finish: ' + JSON.stringify(p.frames().map(f => f.url())) + (await p.locator('#pre').innerHTML()) + told.join('\n')) });
  const got = await out.textContent();
  must(got === 'finished [] kept CSS1Compat', 'a page of an agent gets nothing, and still runs: ' + got);
  must(context.pages().length === 1 && p.url().startsWith(at + '/#settings?page/'), 'it opens and replaces no window');
  await p.getByRole('button', {name: 'Full screen'}).click();
  await p.getByRole('button', {name: 'Smaller'}).waitFor();
  must(await p.getByText('Preview').isVisible() && await p.getByRole('button', {name: 'Close the preview'}).isVisible(), 'in full screen it still says that it is a preview, with a way back');
  await p.frameLocator('#pre iframe').getByRole('heading').click();
  await p.keyboard.press('Escape');
  await p.getByRole('button', {name: 'Full screen'}).waitFor();
  await p.frameLocator('#pre iframe').getByRole('heading').click();
  await p.keyboard.press('Escape');
  await p.locator('#pre').waitFor({state: 'hidden'});
  must(true, 'Escape works, also from in the page');
  for (const name of ['leaves.html', 'post.html', 'home.html']) {
    await open(name); await p.waitForTimeout(1000);
    must(!p.frames().some(f => f.parentFrame() && (f.url() === at + '/' || !f.url().startsWith(at) && f.url().startsWith('http'))), name + ' cannot send its frame elsewhere');
    await p.getByRole('button', {name: 'Close the preview'}).click();
  }
  must(!errors.length, 'nothing goes wrong around it ' + errors.join('; '));
  await browser.close();
})().catch(e => { console.error('✗ ' + e.message); process.exit(1) });
