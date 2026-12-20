const { invoke } = window.__TAURI_INTERNALS__;
const address = document.querySelector('#address');
const confirmed = document.querySelector('output');
const statusLine = document.querySelector('#status');
const change = document.querySelector('#change');
const submit = document.querySelector('#submit');
const heading = document.querySelector('h1');

function edit() {
  heading.textContent = 'Connect to Factory';
  address.hidden = false;
  confirmed.hidden = true;
  change.hidden = true;
  submit.disabled = false;
  submit.textContent = 'Continue';
  statusLine.textContent = '';
  address.select();
}

function displayOrigin(origin) {
  address.hidden = true;
  confirmed.value = origin;
  confirmed.hidden = false;
}

async function connect() {
  change.hidden = true;
  submit.disabled = true;
  submit.textContent = 'Connecting…';
  statusLine.textContent = '';
  try {
    await invoke('connect', { address: confirmed.value });
    edit();
  } catch (error) {
    heading.textContent = 'Could not connect';
    statusLine.textContent = String(error);
    change.hidden = false;
    submit.disabled = false;
    submit.textContent = 'Retry';
  }
}

change.onclick = edit;
document.querySelector('form').onsubmit = async (event) => {
  event.preventDefault();
  if (submit.disabled) return;
  if (!confirmed.hidden) return connect();
  submit.disabled = true;
  const origin = await invoke('normalize', { address: address.value });
  submit.disabled = false;
  if (!origin) {
    statusLine.textContent = 'Enter a host or HTTPS address without a path or password.';
    address.focus();
    return;
  }
  displayOrigin(origin);
  change.hidden = false;
  submit.textContent = 'Connect';
  statusLine.textContent = origin.startsWith('http:')
    ? 'Development only: HTTP is not encrypted.'
    : 'Check this address before you sign in.';
  submit.focus();
};

invoke('last_server').then((origin) => {
  if (!origin) return edit();
  address.value = origin;
  displayOrigin(origin);
  connect();
});
