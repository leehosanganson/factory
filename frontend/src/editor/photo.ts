import { pageFileName } from '../page-names';

// Use the bytes, not the browser's MIME type or the file name. Only GIF bypasses the canvas.
export async function photo(file: File, pasted: boolean) {
  const header = String.fromCharCode(...new Uint8Array(await file.slice(0, 12).arrayBuffer()));
  const kind = /^GIF8[79]a/.test(header) ? 'gif' : header.startsWith('\x89PNG\r\n\x1a\n') ? 'png'
    : header.startsWith('\xff\xd8\xff') ? 'jpeg' : /^RIFF....WEBP/s.test(header) ? 'webp' : '';
  if (!kind) throw new Error('Choose a PNG, JPEG, WebP or GIF.');
  const title = pasted ? 'Picture' : pageFileName(file.name.replace(/\.[^.]+$/, '') || 'Picture').slice(0, -3);
  const bitmap = await createImageBitmap(file).catch(() => null);
  if (!bitmap) throw new Error('Cannot read this picture.');
  let data: Blob = file;
  try {
    if (kind !== 'gif') {
      const scale = Math.min(1, 2560 / Math.max(bitmap.width, bitmap.height));
      const canvas = document.createElement('canvas');
      canvas.width = Math.max(1, Math.round(bitmap.width * scale));
      canvas.height = Math.max(1, Math.round(bitmap.height * scale));
      canvas.getContext('2d')!.drawImage(bitmap, 0, 0, canvas.width, canvas.height);
      data = await new Promise<Blob>((resolve, reject) => canvas.toBlob(blob => blob ? resolve(blob) : reject(new Error('Cannot prepare this picture.')), 'image/' + kind, 0.9));
    }
  } finally {
    bitmap.close();
  }
  if (data.size > 10 * 1024 * 1024) throw new Error('Picture exceeds 10 MB.');
  // Browsers without a WebP encoder return a PNG instead.
  const extension = kind === 'gif' ? 'gif' : data.type === 'image/png' ? 'png' : kind === 'jpeg' && !/\.jpeg$/i.test(file.name) ? 'jpg' : kind;
  const ready = new File([data], title + '.' + extension, { type: kind === 'gif' ? 'image/gif' : data.type });
  const preview = await new Promise<string>((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result));
    reader.onerror = () => reject(reader.error);
    reader.readAsDataURL(ready);
  });
  return { title, ready, preview };
}
