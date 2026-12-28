// quietFor says how long ago an agent sent its last step. It is empty for the first five minutes.
export function quietFor(at: string, now = Date.now()) {
  const minutes = Math.floor((now - Date.parse(at)) / 60_000);
  if (minutes < 5) return '';
  if (minutes < 120) return ` for ${minutes} min`;
  return minutes < 2880 ? ` for ${Math.floor(minutes / 60)} hours` : ` for ${Math.floor(minutes / 1440)} days`;
}
