// The only way out of the sandbox: every connection to this port, and to the
// socket for GitHub's own program, goes over
// standard input and output to the app, which decides what to do with it.
// A frame is: kind (1 byte), connection (4), length (4), data. The kinds are
// Open, Data, End of one direction, Credit for more data, and Reset.
'use strict';
const net = require('net'), fs = require('fs');
const WINDOW = 256 * 1024;
const all = new Map();
let next = 1;
function send(kind, id, data = Buffer.alloc(0)) {
  const h = Buffer.alloc(9);
  h.write(kind, 0, 'latin1'); h.writeUInt32BE(id, 1); h.writeUInt32BE(data.length, 5);
  process.stdout.write(data.length ? Buffer.concat([h, data]) : h);
}
function credit(n) { const b = Buffer.alloc(4); b.writeUInt32BE(n); return b }
function pass(s) {
  const id = next++, c = {s, left: WINDOW};
  all.set(id, c);
  send('O', id);
  s.on('data', d => { send('D', id, d); if ((c.left -= d.length) <= 0) s.pause() });
  s.on('end', () => send('E', id));
  s.on('error', () => {});
  s.on('close', () => { if (all.delete(id)) send('R', id) });
}
const SOCKET = '/tmp/github.sock';
net.createServer({allowHalfOpen: true}, pass).listen(SOCKET, () => {
  fs.chmodSync(SOCKET, 0o666);
  net.createServer({allowHalfOpen: true}, pass).listen(3128, '127.0.0.1', () => send('H', 0));
});
let rest = Buffer.alloc(0);
process.stdin.on('data', d => {
  rest = rest.length ? Buffer.concat([rest, d]) : d;
  while (rest.length >= 9) {
    const n = rest.readUInt32BE(5);
    if (rest.length < 9 + n) break;
    const kind = String.fromCharCode(rest[0]), id = rest.readUInt32BE(1), data = rest.subarray(9, 9 + n), c = all.get(id);
    rest = rest.subarray(9 + n);
    if (!c) continue;
    if (kind === 'D') c.s.write(Buffer.from(data), () => all.has(id) && send('C', id, credit(n)));
    else if (kind === 'E') c.s.end();
    else if (kind === 'R') { all.delete(id); c.s.destroySoon() }
    else if (kind === 'C' && (c.left += data.readUInt32BE(0)) > 0) c.s.resume();
  }
});
// Without the app there is nothing left to do, and the sandbox ends.
process.stdin.on('end', () => process.exit(0));
process.stdout.on('error', () => process.exit(0));
