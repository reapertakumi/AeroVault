// Starts the stand-in for the server (sw.js), then opens the app.
(async () => {
  'use strict';
  const say = (html) => { document.getElementById('msg').innerHTML = html; };
  const repo = '<a href="https://github.com/reapertakumi/AeroVault">AeroVault on GitHub</a>';
  if (!('serviceWorker' in navigator)) {
    return say('This browser can’t run the demo in a private window. Open it in a normal one, or see ' + repo + '.');
  }
  try {
    await navigator.serviceWorker.register('__BASE__/sw.js', { scope: '__BASE__/', updateViaCache: 'none' });
    await navigator.serviceWorker.ready;
    location.replace('__BASE__/app/' + location.hash);
  } catch (e) { say('The demo could not start (' + String(e.message).replace(/</g, '&lt;') + '). See ' + repo + '.'); }
})();
