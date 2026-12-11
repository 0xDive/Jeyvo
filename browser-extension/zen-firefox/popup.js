'use strict';
const $ = (id) => document.getElementById(id);
$('connect').addEventListener('click', async () => {
  const code = $('code').value.trim();
  if (!/^[a-f0-9]{64}$/.test(code)) { $('status').textContent = 'Нужен 64-значный код из панели Jeyvo.'; return; }
  $('connect').disabled = true;
  $('status').textContent = 'Проверка Twitch…';
  try {
    // Host-scoped cookie lookup. No passwords, all-tabs access or full cookie jar.
    const cookie = await browser.cookies.get({url:'https://www.twitch.tv/', name:'auth-token'});
    if (!cookie || !cookie.value) throw new Error('Войдите в Twitch в этом Zen/Firefox.');
    const response = await fetch('http://127.0.0.1:8765/api/twitch/extension/complete', {
      method:'POST', headers:{'Content-Type':'application/json'},
      body:JSON.stringify({code,token:cookie.value}),
      cache:'no-store', credentials:'omit'
    });
    const answer = await response.json();
    if (!response.ok) throw new Error(answer.error || 'Вход не подтверждён Twitch');
    $('status').textContent = 'Подключён аккаунт '+answer.login;
    $('code').value = '';
  } catch(e) { $('status').textContent = e.message || 'Не удалось подключить аккаунт'; }
  finally { $('connect').disabled=false; }
});
