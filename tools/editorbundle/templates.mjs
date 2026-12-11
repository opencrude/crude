import {execFileSync} from 'node:child_process';
import {createHash} from 'node:crypto';
import {mkdtemp, readFile, rm, writeFile} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {dirname, isAbsolute, join, relative, resolve} from 'node:path';
import {fileURLToPath} from 'node:url';
import {gzipSync} from 'node:zlib';

const source = dirname(fileURLToPath(import.meta.url));
const pins = JSON.parse(await readFile(join(source, 'sources.json'), 'utf8'));
const verify = async (archive, pin) => {
  const bytes = await readFile(archive);
  if (createHash('sha256').update(bytes).digest('hex') !== pin.sha256) {
    throw new Error(`${archive} does not match the pinned SHA-256.`);
  }
  return bytes;
};

export async function loadFormat(archive) {
  const bytes = await verify(archive, pins.format);
  const parserSource = execFileSync('tar', ['-xOzf', '-', 'package/esm/vs/editor/contrib/snippet/browser/snippetParser.js'], {input: bytes});
  const license = execFileSync('tar', ['-xOzf', '-', 'package/LICENSE'], {input: bytes, encoding: 'utf8'});
  const format = await import('data:text/javascript;base64,' + parserSource.toString('base64'));
  return {format, license};
}

const caseOperations = new Set(['upcase', 'downcase', 'capitalize', 'pascalcase', 'camelcase', 'kebabcase', 'snakecase']);

function transform(format, value) {
  if (!value) return undefined;
  if (/[^gimuyds]/.test(value.regexp.flags)) throw new Error(`Unknown regex flag: ${value.regexp.flags}`);
  return {pattern: value.regexp.source, flags: value.regexp.flags, format: value.children.map(part => {
    if (part instanceof format.Text) return {text: part.value};
    if (!(part instanceof format.FormatString)) throw new Error('Unknown transform operation.');
    if (part.shorthandName && !caseOperations.has(part.shorthandName)) throw new Error(`Unknown case operation ${part.shorthandName}.`);
    return {group: part.index, operation: part.shorthandName, if: part.ifValue, else: part.elseValue};
  })};
}

function compile(format, parts, depth = 0) {
  if (depth > 32) throw new Error('Template is nested too deeply.');
  return parts.map(part => {
    if (part instanceof format.Text) return {text: part.value};
    if (part instanceof format.Choice) return {choices: part.options.map(option => option.value)};
    if (!(part instanceof format.Placeholder) && !(part instanceof format.Variable)) throw new Error('Unknown template operation.');
    const node = part instanceof format.Placeholder ? {stop: part.index} : {variable: part.name};
    if (part.children.length) node.children = compile(format, part.children, depth + 1);
    if (part.transform) node.transform = transform(format, part.transform);
    return node;
  });
}

function strings(value, field) {
  const result = Array.isArray(value) ? value : [value];
  if (result.some(part => typeof part !== 'string')) throw new Error(`Invalid ${field}.`);
  return result;
}

// Compile a full package before the caller can replace any generated asset.
export async function compileCorpus(folder, format) {
  const pkg = JSON.parse(await readFile(join(folder, 'package.json'), 'utf8'));
  const all = new Map();
  const parser = new format.SnippetParser();
  for (const contribution of pkg.contributes.snippets) {
    for (const name of Object.keys(contribution)) {
      if (!['path', 'language', 'include', 'exclude'].includes(name)) throw new Error(`${contribution.path}: unknown contribution key ${name}`);
    }
    const file = resolve(folder, contribution.path);
    const rel = relative(folder, file).replaceAll('\\', '/');
    if (rel.startsWith('../') || isAbsolute(rel) || !rel.startsWith('snippets/')) throw new Error(`Invalid package path ${contribution.path}`);
    const languages = strings(contribution.language, 'language');
    const include = contribution.include === undefined ? undefined : strings(contribution.include, 'include');
    const exclude = contribution.exclude === undefined ? undefined : strings(contribution.exclude, 'exclude');
    const data = JSON.parse(await readFile(file, 'utf8'));
    for (const [name, raw] of Object.entries(data)) {
      try {
        const def = {...raw};
        // These five pinned descriptions have one upstream metadata typo.
        if (rel === 'snippets/latex/latex-snippets.json' && ['State','If','For','While','Ref'].some(s => name === `Algorithm:${s}`)) {
          if (typeof def.desciption !== 'string' || def.description !== undefined) throw new Error('Pinned metadata correction changed.');
          def.description = def.desciption;
          delete def.desciption;
        }
        for (const key of Object.keys(def)) {
          if (!['prefix','description','body','scope','isFileTemplate'].includes(key)) throw new Error(`Unknown template key ${key}.`);
        }
        if (def.isFileTemplate !== undefined && typeof def.isFileTemplate !== 'boolean') throw new Error('Invalid file-template mode.');
        const body = strings(def.body, 'body').join('\n');
        if (body.length > 65536) throw new Error('Template body exceeds the source limit.');
        const prefix = def.prefix === undefined ? [] : strings(def.prefix, 'prefix');
        const description = def.description === undefined ? '' : strings(def.description, 'description').join('\n');
        if (def.scope !== undefined && typeof def.scope !== 'string') throw new Error('Invalid language scope.');
        const key = `${rel}:${name}`;
        const role = {languages, include, exclude};
        if (all.has(key)) {
          all.get(key).scopes.push(role);
        } else {
          const parsed = parser.parse(body, false, false);
          all.set(key, {id:key, name, prefix, description, scopes:[role], scope:def.scope, fileTemplate:def.isFileTemplate, body:compile(format, parsed.children)});
        }
      } catch (error) {
        throw new Error(`${rel}: ${name}: ${error.message}`);
      }
    }
  }
  return [...all.values()].sort((a,b) => a.id < b.id ? -1 : a.id > b.id ? 1 : 0);
}

async function main(args) {
  const [manifests, parserPackage] = args.filter(argument => argument !== '--check');
  if (!manifests || !parserPackage) throw new Error('Supply the pinned template and format archives.');
  const templateArchive = await verify(manifests, pins.templates);
  const {format, license: parserLicense} = await loadFormat(parserPackage);
  const scratch = process.env.CRUDE_TEMP_DIR || process.env.RUNNER_TEMP || tmpdir();
  const folder = await mkdtemp(join(scratch, 'crude-snippets-'));
  try {
    execFileSync('tar', ['-xzf', '-', '--strip-components', '1'], {input:templateArchive, cwd:folder});
    const entries = await compileCorpus(folder, format);
    const licenses = `friendly-snippets ${pins.templates.revision}\n${await readFile(join(folder, 'LICENSE'), 'utf8')}\nMonaco snippet parser ${pins.format.revision}\n${parserLicense}`;
    const output = join(source, '..', '..', 'text', 'snippet');
    const corpus = gzipSync(JSON.stringify({version:1, source:pins.templates.revision, parser:pins.format.revision, entries}));
    corpus[9] = 255; // Gzip OS byte: do not encode the build host.
    const digest = createHash('sha256').update(corpus).digest('hex') + '\n';
    // This small read-only index rules out ordinary Tab keys before loading
    // the full corpus. File and source scope still belong to the runtime.
    const prefixes = new Set();
    for (const entry of entries) {
      if (entry.fileTemplate) continue;
      for (const scope of entry.scopes) {
        for (const language of scope.languages) {
          const key = language === 'global' || language === 'all' ? '' : language;
          for (const prefix of entry.prefix) {
            if (prefix && !prefix.includes('\n')) prefixes.add(`${key}\t${prefix}`);
          }
        }
      }
    }
    // Generate Go source so an active language server can reload the
    // index when the generator first creates it. A newly created embed
    // sidecar can leave gopls reporting a missing file until a fresh load.
    const sorted = [...prefixes].sort((a,b) => Buffer.compare(Buffer.from(a), Buffer.from(b)));
    const index = [
      '// Code generated by tools/editorbundle/templates.mjs; DO NOT EDIT.',
      '', 'package snippet', '', 'var templatePrefixes = []string{',
      ...sorted.map(key => `\t${JSON.stringify(key)},`),
      '}', '',
    ].join('\n');
    for (const [name,value] of [['templates.json.gz', corpus], ['templates.sha256', digest], ['templates_prefix_gen.go', index], ['template_licenses.txt', licenses]]) {
      const path = join(output, name);
      if (args.includes('--check')) {
        if (!(await readFile(path)).equals(Buffer.from(value))) throw new Error(`Regenerate ${name}.`);
      } else await writeFile(path,value);
    }
    console.log(`Checked ${entries.length} template definitions.`);
  } finally {
    await rm(folder, {recursive:true, force:true});
  }
}

if (import.meta.main) await main(process.argv.slice(2));
