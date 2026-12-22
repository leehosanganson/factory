import { useCallback, useLayoutEffect, useRef } from 'react';

// useLatestCallback returns one function that never changes and always runs the newest version of callback, so passing it
// to a memoised component does not make that component render again.
export function useLatestCallback<Args extends unknown[], Result>(callback: (...args: Args) => Result): (...args: Args) => Result {
  const latest = useRef(callback);
  useLayoutEffect(() => {
    latest.current = callback;
  });
  return useCallback((...args: Args) => latest.current(...args), []);
}
