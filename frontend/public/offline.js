// Try again reloads the page, and so does the browser coming back online. If Factory's
// server still cannot be reached, the service worker shows this page again.
const status = document.getElementById('retry-status');

function tryAgain() {
  status.textContent = 'Trying again…';
  window.location.reload();
}

document.getElementById('retry').addEventListener('click', tryAgain);
window.addEventListener('online', tryAgain);
