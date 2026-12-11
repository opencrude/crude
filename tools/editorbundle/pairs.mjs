import {execFile} from 'node:child_process';
import {createHash} from 'node:crypto';
import {readFile, writeFile} from 'node:fs/promises';
import {createRequire} from 'node:module';
import {join, resolve} from 'node:path';
import {fileURLToPath} from 'node:url';
import {promisify} from 'node:util';

const source = fileURLToPath(new URL('.', import.meta.url));
const require = createRequire(join(resolve(process.env.CRUDE_EDITOR_BUNDLE_DEPS || source), 'package.json'));
const {parse} = require('jsonc-parser');
const catalog = join(source, '..', '..', 'insight', 'catalog');
const {languages} = JSON.parse(await readFile(join(catalog,'authored.json'), 'utf8'));
const profiles = Object.create(null);
const files = new Map();
const curl = promisify(execFile);

function pair(row, label) {
  const fields = Array.isArray(row) ? {open:row[0],close:row[1]} : row;
  if (!fields || Object.keys(fields).some(key => !['open','close','notIn'].includes(key)) ||
      typeof fields.open !== 'string' || typeof fields.close !== 'string' || !fields.open ||
      fields.open.length > 32 || fields.close.length > 32 || /[\0\r\n]/.test(fields.open+fields.close)) {
    throw new Error(`${label}: invalid pair definition`);
  }
  if (fields.notIn && (!Array.isArray(fields.notIn) || fields.notIn.some(kind => !['comment','string','regex'].includes(kind)))) {
    throw new Error(`${label}: unknown excluded context ${fields.notIn}`);
  }
  return fields;
}

for (const [language, record] of Object.entries(languages)) {
  if (!record.editing) continue;
  const match = /Smart Enter and indentation:.*from microsoft\/vscode (extensions\/[^ ]+) at ([a-f0-9]{40}) \(MIT; SHA-256 ([a-f0-9]{64})\)/.exec(record.note);
  if (!match) throw new Error(`${language}: no reviewed VS Code configuration pin`);
  const [,file,revision,digest] = match;
  const url = `https://raw.githubusercontent.com/microsoft/vscode/${revision}/${file}`;
  let content = files.get(url);
  if (!content) {
    const offline = process.env.CRUDE_VSCODE_EDITOR_CONFIG_ROOT;
    if (offline) content = await readFile(join(offline,file));
    else content = (await curl('curl',['-fsSL','--max-time','15',url],{encoding:'buffer'})).stdout;
    files.set(url,content);
  }
  if (createHash('sha256').update(content).digest('hex')!==digest) throw new Error(`${language}: configuration SHA-256 differs`);
  const errors = [];
  const cfg = parse(content.toString(),errors,{allowTrailingComma:true});
  if (errors.length || !cfg) throw new Error(`${language}: invalid language configuration`);
  const closing = (cfg.autoClosingPairs ?? cfg.brackets ?? []).map(row=>pair(row,language));
  const surrounding = (cfg.surroundingPairs ?? closing).map(row=>pair(row,language));
  if (typeof cfg.autoCloseBefore !== 'undefined' && typeof cfg.autoCloseBefore !== 'string') throw new Error(`${language}: invalid autoCloseBefore`);
  profiles[language] = {source:url, sha256:digest, closing, surrounding, before:cfg.autoCloseBefore};
}
const output = join(catalog, 'editor_pairs.json');
const expected = JSON.stringify(profiles, null, 2) + '\n';
if (process.argv.includes('--check')) {
  if (await readFile(output,'utf8')!==expected) throw new Error('Regenerate editor_pairs.json.');
} else await writeFile(output,expected);
console.log(`Checked ${Object.keys(profiles).length} editor pair profiles.`);
