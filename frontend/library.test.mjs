import assert from 'node:assert/strict';
import test from 'node:test';
import { visitGallery } from './library.mjs';

const keys = `
  main/rest main/hover main/press main/focus main/busy main/disabled
  secondary/rest secondary/hover secondary/press secondary/focus secondary/busy secondary/disabled
  quiet/rest quiet/hover quiet/press quiet/focus quiet/busy quiet/disabled
  danger/rest danger/hover danger/press danger/focus danger/busy danger/disabled
  field/rest field/focus field/disabled select segment
  chip/todo chip/needs_you chip/working chip/queued chip/review chip/done chip/stopped chip/failed
  person agent list-row toast ticket/rest ticket/hover ticket/selected priority-menu sheet logo project
  icon/cards icon/addrow icon/removerow icon/addcolumn icon/removecolumn icon/inbox icon/everything
  icon/settings icon/menu icon/workbench icon/calendar icon/digest icon/notifications icon/info
  icon/warning icon/history icon/clock icon/progress icon/todo icon/agent icon/person
  icon/marginnote icon/bubble icon/code icon/edit icon/trash icon/copy icon/back
  icon/previous icon/next icon/sun icon/moon icon/monitor icon/chevrondown icon/chevronup
  icon/more icon/download icon/checkcircle icon/external icon/reply icon/send icon/check
  icon/eye icon/eyeoff icon/failed icon/folder icon/stop icon/save icon/tag
  icon/assign icon/refresh icon/search icon/filter icon/plus icon/expand icon/close
  icon/heading icon/bold icon/italic icon/canvas icon/tidy icon/minus icon/bulletlist
  icon/numberlist icon/checklist icon/link icon/moveup icon/movedown icon/arrow icon/merge
  icon/shield icon/shieldoff icon/goal icon/picture icon/page icon/decision icon/research
  icon/pagenew icon/book icon/pagechanged icon/pageremoved icon/bookmark icon/pause icon/lock
  icon/people icon/pin icon/key icon/pullrequest
`.trim().split(/\s+/);

test('the gallery exports each checked-in key once', async () => {
  const actual = [];
  await visitGallery(async (_page, _theme, parts) => {
    for (const { componentKey } of parts) {
      assert.match(componentKey, /^(light|dark)\/[^/]+/);
      actual.push(componentKey);
    }
  });
  assert.equal(new Set(actual).size, actual.length);
  const expected = ['light', 'dark'].flatMap(theme => keys.map(key => theme + '/' + key));
  assert.deepEqual(actual.sort(), expected.sort());
});
