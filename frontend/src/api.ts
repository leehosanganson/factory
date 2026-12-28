export type ApiError = Error & { code?: string; status?: number; current?: unknown };
// A not_ready answer means the server refused before running the request, so nothing was changed.
// Reads retry with these delays; writes never retry, because the person decides whether to send again.
const readRetryDelaysMs = [1000, 2000, 4000];
const notRespondingMessage = 'Factory is not responding. Check that it is running, then reload this page.';
const notReadyWriteMessage = 'Factory is starting up or busy. Nothing was sent. Try again.';
const waitBeforeRetry = (ms: number, signal?: AbortSignal | null) => new Promise<void>((resolve, reject) => {
  const onAbort = () => { window.clearTimeout(timer); reject(signal?.reason ?? new DOMException('The request was aborted.', 'AbortError')); };
  const timer = window.setTimeout(() => { signal?.removeEventListener('abort', onAbort); resolve(); }, ms);
  signal?.addEventListener('abort', onAbort, { once: true });
});
export const passwordChangeRequiredEvent = 'factory:password-change-required';
export const api = async <T,>(path: string, options: RequestInit = {}, csrf = '', onResponse?: (response: Response) => void): Promise<T> => {
  const method = (options.method || 'GET').toUpperCase();
  for (let attempt = 0; ; attempt++) {
    const headers = new Headers(options.headers || {});
    if (method !== 'GET') headers.set('X-CSRF-Token', csrf);
    const response = await fetch(`/ui/api${path}`, { ...options, headers, credentials: 'same-origin', cache: 'no-store' });
    onResponse?.(response);
    if (response.ok) return (response.status === 204 ? null : response.json()) as Promise<T>;
    let message = `Request failed (${response.status}).`;
    let code = '';
    let current: unknown;
    try {
      const body = await response.json();
      current = body.current;
      if (body.message) message = body.message;
      if (body.error?.code) { code = body.error.code; message = body.error.message || message; }
    } catch { /* Use the bounded status message. */ }
    // A person who must choose a password is sent back to that screen from any other call.
    if (code === 'password_change_required') window.dispatchEvent(new Event(passwordChangeRequiredEvent));
    if (code === 'not_ready') {
      if (method !== 'GET') message = notReadyWriteMessage;
      else if (attempt < readRetryDelaysMs.length) { await waitBeforeRetry(readRetryDelaysMs[attempt], options.signal); continue; }
      else message = notRespondingMessage;
    }
    const error = new Error(message) as ApiError;
    error.code = code;
    if (current !== undefined) error.current = current;
    error.status = response.status;
    throw error;
  }
};


export const idempotency = () => crypto.randomUUID();
