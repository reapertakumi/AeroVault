(() => {
  const $ = (id) => document.getElementById(id);
  let setup = false;
  let ticket = ''; // set once the password was right and a code is needed

  fetch('/api/status').then((r) => r.json()).then((s) => {
    if (s.user) { location.href = '/'; return; }
    if (!s.setupNeeded && window.avPasskey.supported() && !/^[\d.]+$|^\[/.test(location.hostname)) $('passkey').classList.remove('hidden');
    if (s.setupNeeded) {
      setup = true;
      $('subtitle').textContent = 'First run: create the admin account';
      $('submit').textContent = 'Create admin';
      $('confirm-wrap').classList.remove('hidden');
      $('password').autocomplete = 'new-password';
    }
  });

  function askCode() {
    $('pw-wrap').classList.add('hidden');
    $('username').required = $('password').required = false;
    $('code-wrap').classList.remove('hidden');
    $('subtitle').textContent = '2-step login';
    $('submit').textContent = 'Verify';
    $('code').required = true;
    $('code').value = '';
    $('code').focus();
  }
  function askPassword(msg) {
    ticket = '';
    $('code-wrap').classList.add('hidden');
    $('code').required = false;
    $('pw-wrap').classList.remove('hidden');
    $('username').required = $('password').required = true;
    $('subtitle').textContent = 'Sign in to your cloud';
    $('submit').textContent = 'Sign in';
    $('error').textContent = msg || '';
    $('password').value = '';
    $('password').focus();
  }
  $('use-recovery').onclick = () => {
    $('code-label').textContent = 'Recovery code (each one works once)';
    $('code').inputMode = 'text';
    $('code').placeholder = 'abcd-efgh';
    $('use-recovery').classList.add('hidden');
    $('code').focus();
  };
  // a full 6-digit code from the app is sent at once
  $('code').addEventListener('input', () => {
    if ($('code').inputMode === 'numeric' && /^\d{6}$/.test($('code').value.replace(/\s/g, ''))) $('form').requestSubmit();
  });

  async function post(url, body) {
    const r = await fetch(url, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-AV': '1' },
      body: JSON.stringify(body),
    });
    const data = await r.json().catch(() => ({}));
    if (!r.ok) { const e = new Error(data.error || 'Sign in failed'); e.status = r.status; throw e; }
    return data;
  }

  $('passkey').onclick = async () => {
    $('error').textContent = '';
    $('passkey').disabled = true;
    try {
      const b = await post('/api/login/passkey/begin', {});
      const answer = await window.avPasskey.get(b.options);
      await post('/api/login/passkey/finish?ticket=' + encodeURIComponent(b.ticket), answer);
      location.href = '/';
    } catch (err) {
      $('error').textContent = err.name === 'NotAllowedError' ? 'Cancelled, or no passkey for this site on this device' : err.message;
    } finally {
      $('passkey').disabled = false;
    }
  };

  $('form').addEventListener('submit', async (e) => {
    e.preventDefault();
    if ($('submit').disabled) return;
    $('error').textContent = '';
    const username = $('username').value.trim();
    const password = $('password').value;
    if (setup && password !== $('confirm').value) {
      $('error').textContent = 'Passwords do not match';
      return;
    }
    $('submit').disabled = true;
    try {
      if (ticket) {
        await post('/api/login/2fa', { ticket, code: $('code').value });
      } else {
        const d = await post(setup ? '/api/setup' : '/api/login', { username, password });
        if (d.twoFactor) { ticket = d.ticket; askCode(); return; }
      }
      location.href = '/';
    } catch (err) {
      if (ticket && err.status === 410) return askPassword(err.message);
      $('error').textContent = err.message;
      (ticket ? $('code') : $('password')).select();
    } finally {
      $('submit').disabled = false;
    }
  });
})();
