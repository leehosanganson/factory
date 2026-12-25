// One queue for reads with different limits. A read starts only while fewer than its own limit are running, so a
// waiting read of a page that asks for two never becomes the third.
export function readQueue() {
  const waiting = new Map<() => void, number>();
  let running = 0;
  return function queued<T>(read: () => Promise<T>, limit: number, signal: AbortSignal): Promise<T> {
    return new Promise((resolve, reject) => {
      const drop = () => {
        waiting.delete(start);
        reject(signal.reason);
      };
      const start = () => {
        waiting.delete(start);
        signal.removeEventListener('abort', drop);
        running++;
        read().then(resolve, reject).finally(() => {
          running--;
          for (const [next, most] of waiting) if (running < most) next();
        });
      };
      if (running < limit) start();
      else {
        waiting.set(start, limit);
        signal.addEventListener('abort', drop, { once: true });
      }
    });
  };
}
