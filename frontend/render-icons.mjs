// Run node render-icons.mjs in frontend after changing public/favicon.svg.
import { copyFileSync, readFileSync, writeFileSync } from 'node:fs';
import process from 'node:process';
import { chromium } from '@playwright/test';

const svg = readFileSync('public/favicon.svg', 'utf8');
const browser = await chromium.launch({ executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE });
try {
  const page = await browser.newPage();
  for (const size of [32, 192, 512]) {
    for (const maskable of size === 32 ? [false] : [false, true]) {
      const file = size === 32 ? 'favicon.png' : `icon-${maskable ? 'maskable-' : ''}${size}.png`;
      const png = await page.evaluate(async ({ svg, size, maskable }) => {
        const canvas = globalThis.document.createElement('canvas');
        canvas.width = canvas.height = size;
        const ctx = canvas.getContext('2d');
        // A 55% square fits inside the maskable icon's 80% safe circle.
        const side = Math.round(size * (maskable ? 0.55 : 0.68));
        const inset = size === 32 ? 0 : (size - side) / 2;
        const image = new globalThis.Image();
        image.src = 'data:image/svg+xml,' + encodeURIComponent(svg);
        await image.decode();
        ctx.drawImage(image, inset, inset, size - inset * 2, size - inset * 2);
        // The tab's PNG cannot follow the theme, so it takes a blue between the two in the SVG.
        ctx.globalCompositeOperation = 'source-in';
        ctx.fillStyle = size === 32 ? '#5169e5' : 'white';
        ctx.fillRect(0, 0, size, size);
        if (size !== 32) {
          ctx.globalCompositeOperation = 'destination-over';
          ctx.fillStyle = '#334bd7';
          ctx.roundRect(0, 0, size, size, maskable ? 0 : size * 0.22);
          ctx.fill();
        }
        return canvas.toDataURL().split(',')[1];
      }, { svg, size, maskable });
      writeFileSync(`public/${file}`, Buffer.from(png, 'base64'));
    }
  }
  copyFileSync('public/icon-512.png', '../desktop/icons/icon.png');
} finally {
  await browser.close();
}
