import { extract, markup, resolveConfig, stylesheet } from 'emmet';

// One runtime owns this bounded cache. Context and selection are per invocation,
// not part of a cached configuration, and never supply executable JavaScript.
const configs = new Map();
let stylesheetTables;
const maxRepetitions = 256;

function stylesheetIndex(syntax, encoded) {
  stylesheetTables ??= JSON.parse(encoded);
  const {tableForSyntax, tables} = stylesheetTables;
  if (!Object.prototype.hasOwnProperty.call(tableForSyntax, syntax)) {
    throw new RangeError('Unknown stylesheet profile.');
  }
  return tables[tableForSyntax[syntax]];
}

function config(type, syntax, indent, newline, stylesheetData) {
  const key = JSON.stringify([type, syntax, indent, newline]);
  let value = configs.get(key);
  if (!value) {
    if (configs.size >= 12) configs.delete(configs.keys().next().value);
    const cache = type === 'stylesheet' ? {stylesheetSnippets: stylesheetIndex(syntax, stylesheetData)} : {};
    value = resolveConfig({type, syntax, cache, maxRepeat: maxRepetitions,
      options: {'output.indent': indent, 'output.newline': newline}});
    configs.set(key, value);
  }
  return value;
}

// Bound expansion before the upstream converter allocates repeated trees.
// This is a conservative budget, not an abbreviation parser: delimiters in
// text and attributes may also spend the budget, but cannot increase it.
function fits(abbreviation, wrapLines) {
  if (abbreviation.length > 1024) return false;
  let bound = 1;
  for (const match of abbreviation.matchAll(/\*(\d*)/g)) {
    const count = match[1] ? Number(match[1]) : wrapLines;
    if (!Number.isSafeInteger(count) || count > maxRepetitions) return false;
    bound += bound * Math.max(1, count);
    if (bound > maxRepetitions) return false;
  }
  return true;
}

export function expand(request) {
  const {type, syntax, line, cursor, selection, indent, newline} = request;
  const found = request.abbreviation ? {abbreviation: request.abbreviation, start: cursor, end: cursor}
    : extract(line, cursor, {type});
  if (!found) return null;
  if (!fits(found.abbreviation, selection ? selection.split(/\r?\n/).length : 1)) {
    throw new RangeError('Abbreviation exceeds the expansion limit.');
  }
  const cached = config(type, syntax, indent, newline, request.stylesheetIndex);
  const fields = [];
  const options = {...cached.options, 'output.baseIndent': request.baseIndent, 'output.field': (index, text) => {
    if (fields.length >= maxRepetitions) throw new RangeError('Expansion contains too many fields.');
    const field = fields.length;
    fields.push({index, text});
    return '\0' + field + '\0';
  }};
  const active = {...cached, options, text: selection || undefined, context: request.context || undefined};
  const text = (type === 'stylesheet' ? stylesheet : markup)(found.abbreviation, active);
  if (text.length > 65536) throw new RangeError('Expansion exceeds the output limit.');
  return {start: found.start, end: found.end, text, fields};
}
