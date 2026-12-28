// Adds files to a message as a person would, in a session that is open.
const DOT = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==';

module.exports = async (p, must, shot) => {
  const box = p.getByRole('textbox', {name: 'Message'}), bag = p.getByRole('group', {name: 'Added files'});
  const paste = parts => box.evaluate((t, parts) => {
    const d = new DataTransfer;
    if (parts.text) d.setData('text/plain', parts.text);
    if (parts.image) d.items.add(new File([Uint8Array.from(atob(parts.image), c => c.charCodeAt(0))], 'image.png', {type: 'image/png'}));
    return t.dispatchEvent(new ClipboardEvent('paste', {clipboardData: d, bubbles: true, cancelable: true}));
  }, parts);
  const fits = () => p.evaluate(() => document.documentElement.scrollWidth <= innerWidth);

  must(await p.getByRole('button', {name: 'Add files'}).isVisible() && !await bag.isVisible(), 'the message box has a button for files');
  const chosen = p.waitForEvent('filechooser');
  await p.getByRole('button', {name: 'Add files'}).click();
  await (await chosen).setFiles([{name: 'a rather long name of a file with <b>notes</b> that does not fit on a phone.txt', mimeType: 'text/plain', buffer: Buffer.from('plum')},
    {name: 'page.html', mimeType: 'text/html', buffer: Buffer.from('<script>parent.document.title = "ESCAPED"</script>')}]);
  await bag.getByText('page.html').waitFor();
  must(!await paste({image: DOT}) && await bag.locator('.chip').count() === 3, 'an image from the clipboard is added');
  await p.waitForFunction(() => document.querySelector('.att img')?.naturalWidth === 1);
  must(await paste({text: 'words', image: DOT}) && await paste({text: 'words'}) && await bag.locator('.chip').count() === 3, 'pasted text stays text');
  must(await fits(), 'the added files fit');
  must(await p.getByRole('button', {name: 'Send'}).evaluate(b => { const r = b.getBoundingClientRect(); return r.top >= 0 && r.bottom <= innerHeight && b.contains(document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2)) }), 'Send stays on the screen with files');
  await shot(p, 'files-added');
  await bag.getByRole('button', {name: 'Remove image.png'}).click();
  must(await bag.locator('.chip').count() === 2, 'an added file can be removed');
  await paste({image: DOT});
  await p.locator('.cmp input[type=file]').setInputFiles({name: 'big.bin', mimeType: 'application/octet-stream', buffer: Buffer.alloc(10 * 1048576 + 1)});
  must(await p.getByText('big.bin is too large; at most 10 MB.').isVisible() && await bag.locator('.chip').count() === 3, 'a file that is too large is refused with the reason');

  // Only files, without a word.
  await p.getByRole('button', {name: 'Send'}).click();
  const sent = p.locator('#log .u').last();
  await sent.getByText('page.html').waitFor();
  must(!await bag.isVisible(), 'a message can be only files');
  const shown = () => p.waitForFunction(() => [...document.querySelectorAll('#log .u')].at(-1)?.querySelector('img')?.naturalWidth === 1);
  await shown();
  await p.getByText(/The user added these files/).last().waitFor();
  await p.waitForFunction(() => !state.sessions.some(s => s.state === 'running'));
  await p.reload();
  await shown();
  must(await sent.getByRole('link', {name: /page\.html/}).isVisible() && await fits(), 'the conversation shows them, also after a reload');
  await sent.scrollIntoViewIfNeeded();
  await shot(p, 'files-sent');
  const page = await p.evaluate(async () => { const r = await fetch([...document.querySelectorAll('#log .u a')].find(a => /html/.test(a.download)).href); return [r.headers.get('content-type'), r.headers.get('content-disposition')].join(' ') });
  must(/^application\/octet-stream attachment/.test(page) && await p.title() === 'Workmate', 'a page that was added does not open as a page');
};
