// Keep the overlay in user order, independently of when reads finish. A refusal can
// either roll a field back or leave a comment in its original slot for a retry.
export class Writes<Row> {
  private rows: Row[] = [];
  private listeners = new Set<() => void>();
  private last = new Map<string, Promise<unknown>>();
  private queue: (row: Row) => string;
  private session = new AbortController();
  private timeout: number;

  constructor(timeout = 15_000, queue: (row: Row) => string = () => '') {
    this.timeout = timeout;
    this.queue = queue;
  }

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

  add(row: Row) {
    this.publish([...this.rows, row]);
  }

  reset(rows: Row[] = []) {
    this.session.abort();
    this.session = new AbortController();
    this.last.clear();
    this.publish(rows);
  }

  enqueue<T>(row: Row, send: (signal: AbortSignal) => Promise<T>, handlers: {
    retry?: Row;
    saved?: (result: T) => Row | void;
    failed?: (error: unknown) => Row | void;
  } = {}) {
    if (handlers.retry !== undefined) this.replace(handlers.retry, row);
    else this.add(row);
    const session = this.session.signal;
    const key = this.queue(row);
    const result = (this.last.get(key) ?? Promise.resolve()).then(async () => {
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
    const tail = result.catch(() => undefined);
    this.last.set(key, tail);
    void tail.then(() => { if (this.last.get(key) === tail) this.last.delete(key); });
    return result;
  }
}

const cancelled = new Promise<never>(() => {});
