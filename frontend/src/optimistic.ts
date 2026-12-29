// Keep the overlay in user order, independently of when reads finish. A refusal can
// either roll a field back or leave a comment in its original slot for a retry.
export class Writes<Row> {
  private rows: Row[] = [];
  private listeners = new Set<() => void>();
  private last: Promise<unknown> = Promise.resolve();
  private session = new AbortController();
  private timeout: number;

  constructor(timeout = 15_000) { this.timeout = timeout; }

  snapshot = () => this.rows;
  subscribe = (listener: () => void) => {
    this.listeners.add(listener);
    return () => { this.listeners.delete(listener); };
  };

  private publish(rows: Row[]) {
    this.rows = rows;
    for (const listener of this.listeners) listener();
  }

  replace(row: Row, next?: Row | void) {
    if (!this.rows.includes(row)) return;
    this.publish(next === undefined ? this.rows.filter(item => item !== row) : this.rows.map(item => item === row ? next : item));
  }

  reset(rows: Row[] = []) {
    this.session.abort();
    this.session = new AbortController();
    this.last = Promise.resolve();
    this.publish(rows);
  }

  enqueue<T>(row: Row, send: (signal: AbortSignal) => Promise<T>, handlers: {
    retry?: Row;
    saved?: (result: T) => Row | void;
    failed?: (error: unknown) => Row | void;
  } = {}) {
    if (handlers.retry !== undefined) this.replace(handlers.retry, row);
    else this.publish([...this.rows, row]);
    const session = this.session.signal;
    const result = this.last.then(async () => {
      // An old session must neither send the next write nor report a stale success to its caller.
      if (session.aborted) return cancelled;
      if (!this.rows.includes(row)) return;
      const timeout = new AbortController();
      const timer = setTimeout(() => timeout.abort(), this.timeout);
      try {
        const value = await send(AbortSignal.any([session, timeout.signal]));
        if (session.aborted) return cancelled;
        this.replace(row, handlers.saved?.(value));
      } catch (error) {
        if (session.aborted) return cancelled;
        this.replace(row, handlers.failed?.(error));
        throw error;
      } finally { clearTimeout(timer); }
    });
    this.last = result.catch(() => undefined);
    return result;
  }
}

const cancelled = new Promise<never>(() => {});
