const { invoke } = window.__TAURI_INTERNALS__;
const $ = selector => document.querySelector(selector);
const address = $('#address');
const confirmed = $('output');
const delays = [2, 5, 15, 30, 60];
let entries = [];
let current;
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

function edit() {
  screen('form', 'Connect to Factory');
  address.hidden = false;
  confirmed.hidden = true;
  $('#hint').textContent = '';
  $('#back').hidden = !entries.length;
  $('#submit').textContent = 'Continue';
  address.select();
}

$('form').onsubmit = async event => {
  event.preventDefault();
  if (!confirmed.hidden) return selectServer(confirmed.value);
  const origin = await invoke('normalize', { address: address.value });
  if (!origin) {
    $('#hint').textContent = 'Enter a host or HTTPS address without a path or password.';
    address.focus();
    return;
  }
  address.hidden = true;
  confirmed.value = origin;
  confirmed.hidden = false;
  $('#back').hidden = false;
  $('#submit').textContent = 'Connect';
  $('#hint').textContent = origin.startsWith('http:')
    ? 'Development only: HTTP is not encrypted.'
    : 'Check this address before you sign in.';
  $('#submit').focus();
};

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
  clearTimeout(timer);
  current = null;
  try {
    entries = await invoke('saved_servers');
    if (!entries.length) return edit();
    if (startup || origin) return selectServer(origin || entries[0].origin);
    screen('#servers', 'Saved servers');
    $('ul').replaceChildren(...entries.map(row));
  } catch (error) {
    edit();
    $('#error').textContent = String(error);
  }
}

function selectServer(origin) {
  current = origin;
  attempts = 0;
  $('strong').textContent = entries.find(entry => entry.origin === origin)?.name || new URL(origin).hostname;
  $('#connection small').textContent = origin;
  connect();
}

async function connect() {
  screen('#connection', 'Connecting…');
  $('#message').textContent = '';
  $('#retry').disabled = $('#switch').disabled = true;
  try {
    await invoke('connect', { address: current });
  } catch (error) {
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
switchServer(null, true);
