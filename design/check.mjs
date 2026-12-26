// Checks a brandbook: does each value still match the place it came from, and
// does the page open by itself. Needs only Node; `brandbook.mjs new` puts a copy
// in design/, so a project can check without the skill.
//
//	node design/check.mjs          the project this file is in
//	node check.mjs FOLDER          another project
//
// Exit 0 right, 1 something to repair, 2 no brandbook there.
import { existsSync, readFileSync, readdirSync, realpathSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const here = fileURLToPath(import.meta.url);
export function main(root) {
  const design = join(root, "design"), tokens = join(design, "tokens.css");
  if (!existsSync(tokens)) return console.error(`check: no ${tokens}`), 2;
  const css = readFileSync(tokens, "utf8"), wrong = [], open = [];
  const defined = new Set([...css.matchAll(/(--[\w-]+)\s*:/g)].map((m) => m[1]));
  let sourced = 0;
  for (const t of tokensOf(css)) {
    const why = problem(root, t);
    if (why) wrong.push(`design/tokens.css:${t.line}: ${t.name}: ${why}`);
    else if (/^from\s/.test(t.note)) sourced++;
  }
  if (!existsSync(join(design, "README.md"))) wrong.push("design/README.md is missing");
  const pages = walk(design).filter((f) => /\.(html|css|md)$/.test(f));
  if (!pages.some((f) => /^[^/]+\.html$/.test(f))) wrong.push("design/ has no page to show (brandbook.html)");
  for (const file of pages) {
    const text = readFileSync(join(design, file), "utf8"), at = (i) => `design/${file}:${text.slice(0, i).split("\n").length}`;
    for (const m of text.matchAll(/\{\{[^}]*\}\}/g)) wrong.push(`${at(m.index)}: not filled in: ${m[0]}`);
    for (const m of text.matchAll(/\[\[([^\]]+)\]\]/g)) open.push(`${at(m.index)}: ${m[1]}`);
    if (file.endsWith(".md")) continue;
    for (const m of text.matchAll(/var\(\s*(--[\w-]+)/g)) if (!defined.has(m[1]) && !new RegExp(`${m[1]}\\s*:`).test(text)) wrong.push(`${at(m.index)}: ${m[1]} is not in tokens.css`);
    for (const m of text.matchAll(/\bdata-(?:token|value|pair)="([^"]*)"/g)) for (const n of m[1].split(/\s+/)) if (!defined.has(n)) wrong.push(`${at(m.index)}: ${n} is not in tokens.css`);
    for (const { ref, index } of refs(text)) {
      if (/^(https?:)?\/\//i.test(ref)) wrong.push(`${at(index)}: comes from the network: ${ref}`);
      else if (!existsSync(resolve(design, dirname(file), decodeURIComponent(ref.replace(/[?#].*$/, ""))))) wrong.push(`${at(index)}: no such file: ${ref}`);
    }
  }
  for (const o of open) console.log(`missing: ${o}`);
  for (const w of wrong) console.error(w);
  console.log(wrong.length ? `check: ${wrong.length} to repair. If the project changed, change design/tokens.css after it and look at the page again` : `check: right; ${sourced} values are the same as where they came from`);
  return wrong.length ? 1 : 0;
}

// One token on a line, and after it where it came from.
export function tokensOf(css) {
  return css.split(/\r?\n/).flatMap((text, i) => {
    const m = /^\s*(?:[^{}]*\{)?\s*(--[\w-]+)\s*:\s*(.*?)\s*;\s*(?:\/\*\s*(.*?)\s*\*\/)?\s*\}?\s*$/.exec(text);
    return m ? [{ line: i + 1, name: m[1], value: m[2], note: m[3] ?? "" }] : [];
  });
}

const flat = (s) => s.replace(/\s+/g, " ").replace(/ ?([:=,;(){}"'`]) ?/g, "$1").toLowerCase();
const plain = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
// The text by itself, not as a part of a longer word or number.
const whole = (s) => `${/^[\w.#-]/.test(s) ? "(?<![\\w.#-])" : ""}${plain(s)}${/[\w%-]$/.test(s) ? "(?![\\w%.-])" : ""}`;

function problem(root, { value, note }) {
  if (value.includes(";")) return "put each token on a line of its own";
  if (/^own:\s*\S/.test(note)) return "";
  const m = /^from\s+(\S+)(?:\s+(.+))?$/.exec(note);
  if (!m) return 'say where it came from: /* from FILE NAME */, /* from FILE "text around it" */, /* from FILE */ or /* own: why */';
  const [, file, rest] = m;
  if (!existsSync(join(root, file))) return `${file} is not there any more`;
  const text = flat(readFileSync(join(root, file), "utf8")), want = flat(value);
  if (!rest) return new RegExp(whole(want)).test(text) ? "" : `${value} is not in ${file} any more`;
  if (/^".*"$/.test(rest)) {
    const part = flat(rest.slice(1, -1));
    if (!part.includes(want)) return `${value} is not in the text ${rest}`;
    return new RegExp(whole(part)).test(text) ? "" : `${rest} is not in ${file} any more`;
  }
  const name = `(?<![\\w-])${plain(flat(rest))}["'\`]?[:=]["'\`]?`;
  if (new RegExp(`${name}${plain(want)}(?![\\w%.-])`).test(text)) return "";
  const now = new RegExp(`${name}([^;}\\n]{0,60})`).exec(text)?.[1];
  return now === undefined ? `${rest} is not in ${file} any more` : `${value} here, but ${now} in ${file}`;
}

// What a page fetches when it opens. A link that somebody clicks is not that.
export function refs(text) {
  const out = [];
  for (const re of [/<(?:link|img|script|source|iframe|video|audio)\b[^>]*?\s(?:src|href)\s*=\s*["']([^"']+)["']/gi, /url\(\s*["']?([^"')]+)["']?\s*\)/gi, /@import\s+["']([^"']+)["']/gi])
    for (const m of text.matchAll(re)) if (!/^(data:|#|\{\{)/.test(m[1])) out.push({ ref: m[1], index: m.index });
  return out;
}

function walk(dir, under = "") {
  return readdirSync(join(dir, under), { withFileTypes: true }).flatMap((e) =>
    e.isDirectory() ? (e.name.startsWith(".") || e.name === "node_modules" ? [] : walk(dir, `${under}${e.name}/`)) : [`${under}${e.name}`]);
}

if (process.argv[1] && realpathSync(process.argv[1]) === realpathSync(here)) process.exitCode = main(process.argv[2] ?? join(dirname(here), ".."));
