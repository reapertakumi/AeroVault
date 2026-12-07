(() => {
  const $ = (id) => document.getElementById(id);
  let setup = false;

  fetch('/api/status').then((r) => r.json()).then((s) => {
    if (s.user) { location.href = '/'; return; }
    if (s.setupNeeded) {
      setup = true;
      $('heading').textContent = 'Set up AeroVault';
      $('subtitle').textContent = 'First run: create the administrator account.';
      $('submit').textContent = 'Create admin';
      $('confirm-wrap').classList.remove('hidden');
      $('password').autocomplete = 'new-password';
    }
  });

  $('form').addEventListener('submit', async (e) => {
    e.preventDefault();
    $('error').textContent = '';
    const username = $('username').value.trim();
    const password = $('password').value;
    if (setup && password !== $('confirm').value) {
      $('error').textContent = 'Passwords do not match';
      return;
    }
    $('submit').disabled = true;
    try {
      const r = await fetch(setup ? '/api/setup' : '/api/login', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-AV': '1' },
        body: JSON.stringify({ username, password }),
      });
      const data = await r.json().catch(() => ({}));
      if (!r.ok) throw new Error(data.error || 'Sign in failed');
      location.href = '/';
    } catch (err) {
      $('error').textContent = err.message;
      $('password').select();
    } finally {
      $('submit').disabled = false;
    }
  });
})();
