import {createHash} from 'node:crypto';
import {readFile, writeFile} from 'node:fs/promises';
import {createRequire} from 'node:module';
import {join, resolve} from 'node:path';
import {fileURLToPath} from 'node:url';

const source = fileURLToPath(new URL('.', import.meta.url));
const dependencies = resolve(process.env.CRUDE_EDITOR_BUNDLE_DEPS || source);
const require = createRequire(join(dependencies, 'package.json'));
const esbuild = require('esbuild');
const {resolveConfig, parseStylesheetSnippets} = require('emmet');
const lock = JSON.parse(await readFile(join(source, 'package-lock.json'), 'utf8'));
const profiles = JSON.parse(await readFile(join(source, '..', '..', 'insight', 'catalog', 'abbreviations.json'), 'utf8'));
// Build with Emmet's own parser. Several syntaxes share the same index, so
// store it once and decode it only when a stylesheet uses it.
const tableForSyntax = {};
const tables = [];
for (const {type, syntax} of Object.values(profiles)) {
  if (type !== 'stylesheet') continue;
  const {snippets} = resolveConfig({type, syntax});
  const table = JSON.stringify(parseStylesheetSnippets(snippets));
  let index = tables.indexOf(table);
  if (index < 0) index = tables.push(table) - 1;
  tableForSyntax[syntax] = index;
}
const stylesheetIndex = JSON.stringify({tableForSyntax, tables: tables.map(table => JSON.parse(table))}) + '\n';
const options = {absWorkingDir: source, entryPoints: ['emmet.mjs'], bundle: true, minify: true,
  platform: 'neutral', format: 'iife', globalName: 'CrudeEmmet', target: 'es2020',
  nodePaths: [join(dependencies, 'node_modules')], legalComments: 'none', write: false};
const result = await esbuild.build(options);
const bundle = result.outputFiles[0].text;
const notices = [];
const sources = [];
for (const name of ['emmet', '@emmetio/abbreviation', '@emmetio/css-abbreviation', '@emmetio/scanner']) {
  const installed = join(dependencies, 'node_modules', name);
  const actual = JSON.parse(await readFile(join(installed, 'package.json'), 'utf8'));
  const pin = lock.packages[`node_modules/${name}`];
  if (actual.name !== name || actual.version !== pin?.version || !pin.integrity?.startsWith('sha512-')) {
    throw new Error(`Run npm ci to install the pinned ${name} package.`);
  }
  notices.push(`${name} ${pin.version}\n${await readFile(join(installed, 'LICENSE'), 'utf8')}`);
  sources.push({name, version: pin.version, integrity: pin.integrity});
}
if (esbuild.version !== lock.packages['node_modules/esbuild'].version) throw new Error('Wrong esbuild version.');
const digest = value => createHash('sha256').update(value).digest('hex');
const inventory = JSON.stringify({sources, esbuild: esbuild.version, sha256: digest(bundle), stylesheetSHA256: digest(stylesheetIndex)}, null, 2) + '\n';
const output = join(source, '..', '..', 'text', 'emmet');
for (const [file, value] of [['bundle.js', bundle], ['stylesheet_index.json', stylesheetIndex], ['licenses.txt', notices.join('\n')], ['bundle.json', inventory]]) {
  const path = join(output, file);
  if (process.argv.includes('--check')) {
    if (await readFile(path, 'utf8') !== value) throw new Error(`Regenerate ${file}.`);
  } else {
    await writeFile(path, value);
  }
}
