const { invoke } = window.__TAURI_INTERNALS__;
const $ = selector => document.querySelector(selector);
const address = $('#address');
const confirmed = $('output');
const delays = [2, 5, 15, 30, 60];
let entries = [];
let current;
let confirmation;
let revision = 0;
let attempts = 0;
let timer;

function screen(selector, title) {
  clearTimeout(timer);
  $('#error').textContent = '';
  $('h1').textContent = title;
  for (const panel of document.querySelectorAll('form, section')) {
    panel.hidden = !panel.matches(selector);
  }
}

function discard() {
  revision++;
  if (confirmation) invoke('cancel', { id: confirmation.id });
  confirmation = null;
}

function edit() {
  discard();
  screen('form', 'Connect to Factory');
  address.hidden = false;
  confirmed.hidden = true;
  $('#notify').hidden = true;
  $('#hint').textContent = '';
  $('#back').hidden = !entries.length;
  $('#submit').textContent = 'Continue';
  address.select();
}

$('form').onsubmit = async event => {
  event.preventDefault();
  if (confirmation) {
    const { origin, id } = confirmation;
    confirmation = null;
    return selectServer(origin, id);
  }
  const request = ++revision;
  const pending = invoke('normalize', { address: address.value });
  if (address.value.includes('#')) address.value = '';
  const result = await pending;
  if (request !== revision) {
    if (result) invoke('cancel', { id: result.id });
    return;
  }
  if (!result) {
    $('#hint').textContent = 'Enter a host, HTTPS address or complete invitation link.';
    address.focus();
    return;
  }
  confirmServer(result);
};

function confirmServer(result) {
  current = null;
  confirmation = result;
  const { origin, invite } = result;
  screen('form', invite ? 'Open invitation from ' + new URL(origin).host + '?' : 'Connect to Factory');
  address.value = origin;
  address.hidden = true;
  confirmed.value = origin;
  confirmed.hidden = false;
  $('#notify').hidden = entries.some(entry => entry.origin === origin);
  $('#notify input').checked = true;
  $('#back').hidden = false;
  $('#submit').textContent = invite ? 'Open invitation' : 'Connect';
  $('#hint').textContent = origin.startsWith('http:')
    ? 'Development only: HTTP is not encrypted.'
    : 'Check this address before you sign in.';
  $('#back').focus();
}

async function receiveLink(startup = false) {
  const request = ++revision;
  clearTimeout(timer);
  const result = await invoke('normalize');
  if (request !== revision) return;
  if (result) {
    entries = await invoke('saved_servers');
    if (request === revision) confirmServer(result);
  } else if (startup) switchServer(null, true);
}

function row({ name, origin }) {
  const item = document.createElement('li');
  const open = document.createElement('button');
  const url = document.createElement('small');
  open.textContent = name;
  url.textContent = origin;
  open.append(url);
  open.onclick = () => selectServer(origin);
  const remove = document.createElement('button');
  remove.textContent = 'Remove';
  remove.setAttribute('aria-label', `Remove ${origin}`);
  remove.onclick = async () => {
    if (!window.confirm(`Remove ${origin} and delete its local sign-in data?`)) return;
    try {
      await invoke('remove_server', { address: origin });
      if (!current) await switchServer();
    } catch (error) {
      $('#error').textContent = String(error);
    }
  };
  item.append(open, remove);
  return item;
}

async function switchServer(origin, startup = false) {
  discard();
  const request = revision;
  clearTimeout(timer);
  current = null;
  try {
    entries = await invoke('saved_servers');
    if (request !== revision) return;
    if (!entries.length) return edit();
    if (startup || origin) return selectServer(origin || entries[0].origin);
    screen('#servers', 'Saved servers');
    $('ul').replaceChildren(...entries.map(row));
  } catch (error) {
    edit();
    $('#error').textContent = String(error);
  }
}

function selectServer(origin, id) {
  current = origin;
  attempts = 0;
  $('strong').textContent = entries.find(entry => entry.origin === origin)?.name || new URL(origin).hostname;
  $('#connection small').textContent = origin;
  connect(id);
}

async function connect(id) {
  screen('#connection', 'Connecting…');
  $('#message').textContent = '';
  $('#retry').disabled = $('#switch').disabled = true;
  try {
    await invoke('connect', { address: current, id, notifications: $('#notify input').checked });
  } catch (error) {
    if (id) {
      await invoke('cancel', { id });
      // A newer link replaced this confirmation while it was opening: show it, not an error.
      const next = await invoke('normalize');
      if (next) {
        if (confirmation?.id !== next.id) receiveLink();
        return;
      }
    }
    offline(String(error));
  }
}

function connected() {
  // A page that immediately navigates to a failing URL must not restart the loop.
  clearTimeout(timer);
  timer = setTimeout(() => { attempts = 0; }, 60000);
}

function offline(error) {
  if (!current) return;
  screen('#connection', 'Server unavailable');
  $('#retry').disabled = $('#switch').disabled = false;
  $('#message').textContent = error || 'Check the address, network and server certificate.';
  if (!error && attempts < delays.length) {
    const seconds = delays[attempts++];
    $('#message').textContent += ` Retrying in ${seconds}s.`;
    timer = setTimeout(connect, seconds * 1000);
  }
}

$('#back').onclick = () => confirmed.hidden ? switchServer() : edit();
$('#add').onclick = () => { address.value = ''; edit(); };
$('#switch').onclick = () => switchServer();
$('#retry').onclick = () => selectServer(current);
receiveLink(true);
