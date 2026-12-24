// Draws the icon of Workmate in every size: two prompt signs, side by side,
// that make a W. Run it after a change, and commit what it writes:
//
//	node cmd/workmate/icon.js
//	cd cmd/workmate && go run github.com/tc-hib/go-winres@v0.3.3 make --in icon.json --arch amd64,arm64 --out icon
//
// It writes icon.ico (Windows: the program, the window and the tray), icon.png
// (the same on Linux), and in web/ icon.svg (a tab), icon.png (a phone, which cuts
// its own shape) and icon-192.png and icon-512.png (shown as they are).
const {chromium} = require('playwright');
const fs = require('fs'), path = require('path');

const V = (x, color) => `<path fill="${color}" d="M${x - 14.5} 17h10L${x} 34l4.5-17h10L${x + 5} 47h-10z"/>`;
// size: how large the W is. round: the corners; a phone cuts those itself.
const icon = (size, round) => `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><rect width="64" height="64" rx="${round}" fill="#14414a"/><g transform="translate(32 32) scale(${size}) translate(-32 -32)">${V(21.5, '#7fd6cb')}${V(42.5, '#e8f2ef')}</g></svg>\n`;

(async () => {
  const browser = await chromium.launch(), page = await browser.newPage();
  const png = async (svg, size) => {
    await page.setViewportSize({width: size, height: size});
    await page.setContent(`<style>*{margin:0}svg{display:block;width:${size}px}</style>` + svg);
    return page.screenshot({omitBackground: true});
  };
  // Small ones get a larger W and less round corners, so it stays readable.
  const at = size => size <= 24 ? icon(1.16, 8) : size <= 48 ? icon(1.08, 11) : icon(1, 13);
  const sizes = [16, 20, 24, 32, 40, 48, 64, 128, 256], images = [];
  for (const s of sizes) images.push(await png(at(s), s));
  const head = Buffer.alloc(6 + 16 * sizes.length); head.writeUInt16LE(1, 2); head.writeUInt16LE(sizes.length, 4);
  let from = head.length;
  sizes.forEach((s, i) => {
    const e = 6 + 16 * i;
    head[e] = head[e + 1] = s % 256; head.writeUInt16LE(1, e + 4); head.writeUInt16LE(32, e + 6);
    head.writeUInt32LE(images[i].length, e + 8); head.writeUInt32LE(from, e + 12); from += images[i].length;
  });
  const web = path.join(__dirname, '..', '..', 'web');
  fs.writeFileSync(path.join(__dirname, 'icon.ico'), Buffer.concat([head, ...images]));
  fs.writeFileSync(path.join(__dirname, 'icon.png'), images.at(-1));
  fs.writeFileSync(path.join(web, 'icon.svg'), icon(1.08, 11));
  fs.writeFileSync(path.join(web, 'icon.png'), await png(icon(.84, 0), 512));
  for (const s of [192, 512]) fs.writeFileSync(path.join(web, `icon-${s}.png`), await png(icon(1, 13), s));
  await browser.close();
})();
