// SPDX-License-Identifier: AGPL-3.0-only

// VitePress fails the build on a link to a missing page; this fails it on a
// link to a missing heading too, as most links in docs/ point at sections.
import { readdirSync, readFileSync } from 'node:fs';
import path from 'node:path';

const dist = path.resolve(import.meta.dirname, '.vitepress/dist');
const base = '/wickframe/';
const html = readdirSync(dist, { recursive: true }).filter((f) => f.endsWith('.html'));
const ids = new Map(
  html.map((f) => [
    f,
    new Set([...readFileSync(path.join(dist, f), 'utf8').matchAll(/\sid="([^"]+)"/g)].map((m) => m[1])),
  ]),
);
const broken = [];
for (const f of html) {
  for (const [, raw] of readFileSync(path.join(dist, f), 'utf8').matchAll(/\shref="([^"]*#[^"]+)"/g)) {
    const href = raw.replaceAll('&amp;', '&');
    if (/^[a-z]+:/i.test(href)) continue;
    const [page, hash] = href.split('#');
    let target = f;
    if (page) {
      const p = page.startsWith(base) ? page.slice(base.length) : path.posix.join(path.posix.dirname(f), page);
      target = p === '' || p.endsWith('/') ? `${p}index.html` : `${p.replace(/\.html$/, '')}.html`;
    }
    if (!ids.get(target)?.has(decodeURIComponent(hash))) broken.push(`${f}: ${href}`);
  }
}
if (broken.length) {
  console.error(`${broken.length} links to a missing heading:\n${broken.join('\n')}`);
  process.exit(1);
}
console.log(`checked the headings linked from ${html.length} pages`);
