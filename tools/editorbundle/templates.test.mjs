import assert from 'node:assert/strict';
import {mkdir, mkdtemp, rm, writeFile} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {test} from 'node:test';
import {compileCorpus, loadFormat} from './templates.mjs';

test('the packaging compiler rejects an entire candidate with an unsupported entry', async t => {
  const {format} = await loadFormat(process.argv[2]);
  const scratch = process.env.CRUDE_TEMP_DIR || process.env.RUNNER_TEMP || tmpdir();
  const folder = await mkdtemp(join(scratch, 'crude-snippet-candidate-'));
  t.after(() => rm(folder, {recursive: true, force: true}));
  await mkdir(join(folder, 'snippets'));
  await writeFile(join(folder, 'package.json'), JSON.stringify({
    contributes: {snippets: [{language: 'html', path: './snippets/example.json'}]},
  }));
  const file = join(folder, 'snippets', 'example.json');
  const valid = {prefix: 'h', body: '<h1>${1:Title}</h1>'};
  await writeFile(file, JSON.stringify({Heading: valid}));
  const entries = await compileCorpus(folder, format);
  assert.equal(entries.length, 1);
  assert.deepEqual(entries[0].body, [
    {text: '<h1>'}, {stop: 1, children: [{text: 'Title'}]}, {text: '</h1>'},
  ]);
  for (const [spec, diagnostic] of [
    [{...valid, body: '${1/(.*)/${1:/shuffle}/}'}, 'Unknown case operation shuffle.'],
    [{...valid, command: 'not supported'}, 'Unknown template key command.'],
  ]) {
    await writeFile(file, JSON.stringify({Heading: valid, Unsupported: spec}));
    await assert.rejects(compileCorpus(folder, format), {
      message: `snippets/example.json: Unsupported: ${diagnostic}`,
    });
  }
});
