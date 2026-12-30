import assert from 'node:assert/strict';
import { hash } from 'node:crypto';
import { copyFileSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';

const output = process.env.FACTORY_ASSET_OUT_DIR;
const font = 'InterVariable.woff2';
const notice = 'Inter-LICENSE.txt';

const inter41 = {
  [font]: '693b77d4f32ee9b8bfc995589b5fad5e99adf2832738661f5402f9978429a8e3',
  [notice]: '262481e844521b326f5ecd053e59b98c8b2da78c8ee1bdbb6e8174305e54935a',
};

function checkInter(directory) {
  for (const [name, expected] of Object.entries(inter41)) {
    const actual = hash('sha256', readFileSync(join(directory, name)));
    assert.equal(actual, expected, `${name} does not match Inter 4.1`);
  }
}

test('the production dashboard ships the Inter 4.1 font and its notice', () => {
  checkInter(output);
});

test('the packaging check rejects missing or substituted notices until restored', (context) => {
  const fixture = mkdtempSync(join(tmpdir(), 'inter-assets-'));
  context.after(() => rmSync(fixture, { recursive: true, force: true }));
  copyFileSync(join(output, font), join(fixture, font));
  const target = join(fixture, notice);
  assert.throws(() => checkInter(fixture), /Inter-LICENSE\.txt/);
  for (const replacement of [readFileSync(join(output, 'index.html')), Buffer.alloc(1_000_000)]) {
    writeFileSync(target, replacement);
    assert.throws(() => checkInter(fixture), /Inter-LICENSE\.txt/);
  }
  copyFileSync(join(output, notice), target);
  checkInter(fixture);
});
