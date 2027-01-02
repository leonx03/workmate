// What a browser does with a notice while Workmate is closed: it shows one of these texts,
// and a click opens Workmate. The same ones are in internal/server/push.go. It asks nothing, keeps
// nothing, and has no part in how the page loads, so no old page can stay because of it.
const TEXTS = ['A key change worked.', 'A key change did not work.', 'A key change needs you.',
  'A thread worked.', 'A thread did not work.', 'A thread needs you.',
  'A drive is almost full.'];

// A new version takes over at once.
addEventListener('install', () => skipWaiting());

addEventListener('push', e => {
  const text = TEXTS.find(t => t === e.data?.text());
  if (text) e.waitUntil(registration.showNotification('Workmate', {body: text, tag: text, renotify: true, icon: '/icon-192.png'}));
});

// Nothing of the message says what opens.
addEventListener('notificationclick', e => {
  e.notification.close();
  e.waitUntil(clients.matchAll({type: 'window', includeUncontrolled: true}).then(all => {
    const open = all.find(c => new URL(c.url).pathname === '/');
    return open ? open.focus() : clients.openWindow('/');
  }));
});
