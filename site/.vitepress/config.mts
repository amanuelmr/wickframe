// SPDX-License-Identifier: AGPL-3.0-only

import { readdirSync, readFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';
import { defineConfig, type DefaultTheme } from 'vitepress';

// The site is built from docs/ as it is in the repository, so a page reads the
// same on GitHub and here.
const docs = path.resolve(import.meta.dirname, '../../docs');
const repo = 'https://github.com/amanuelmr/wickframe';

// Pages outside this package resolve imports from docs/ upwards, which never
// reaches site/node_modules, so they get the Vue that VitePress uses.
const vitepress = createRequire(import.meta.url).resolve('vitepress');
const vue = path.dirname(createRequire(vitepress).resolve('vue/package.json'));

// A page's title is its first heading.
const title = (file: string) =>
  readFileSync(path.join(docs, file), 'utf8').match(/^# (.+)$/m)?.[1] ?? file;

const pages = (dir: string): DefaultTheme.SidebarItem[] =>
  readdirSync(path.join(docs, dir))
    .filter((f) => f.endsWith('.md') && f !== 'README.md' && f !== 'template.md')
    .sort()
    .map((f) => ({ text: title(`${dir}/${f}`), link: `/${dir}/${f.replace(/\.md$/, '')}` }));

// GitHub's heading ids, so an anchor works on GitHub and on the site alike.
const slugify = (s: string) =>
  s
    .trim()
    .toLowerCase()
    .replace(/[^\p{L}\p{N}\s_-]/gu, '')
    .replace(/\s/g, '-');

export default defineConfig({
  title: 'Wickframe',
  description: 'Free, open-source, self-hostable charting and technical analysis',
  base: '/wickframe/',
  srcDir: docs,
  rewrites: { 'README.md': 'index.md', ':dir/README.md': ':dir/index.md' },
  cleanUrls: true,
  vite: { resolve: { alias: [{ find: /^vue($|\/)/, replacement: `${vue}$1` }] } },
  lastUpdated: false,
  markdown: {
    anchor: { slugify },
    attrs: { disable: true }, // GitHub has no {.class} syntax, and the ADR template ends headings in {placeholders}
    config: (md) => {
      // Vue would read {{ }} in inline code, such as Go template fields, as its own.
      const code = md.renderer.rules.code_inline;
      md.renderer.rules.code_inline = (tokens, i, options, env, self) =>
        (code?.(tokens, i, options, env, self) ?? '').replace('<code', '<code v-pre');
      const fence = md.renderer.rules.fence;
      md.renderer.rules.fence = (tokens, i, options, env, self) => {
        const t = tokens[i];
        if (t?.info.trim() === 'mermaid')
          return `<Mermaid code="${encodeURIComponent(t.content)}" />`;
        return fence ? fence(tokens, i, options, env, self) : self.renderToken(tokens, i, options);
      };
      // Links that leave docs/, such as to deploy/compose or SECURITY.md, go to GitHub.
      md.core.ruler.push('repo-links', (state) => {
        const from = path.posix.dirname((state.env as { relativePath?: string }).relativePath ?? '');
        for (const block of state.tokens)
          for (const t of block.children ?? []) {
            const href = t.type === 'link_open' ? t.attrGet('href') : null;
            if (!href || /^[a-z]+:|^#|^\//i.test(href)) continue;
            const target = path.posix.normalize(path.posix.join('docs', from, href));
            if (!target.startsWith('docs/')) t.attrSet('href', `${repo}/blob/main/${target}`);
          }
      });
    },
  },
  themeConfig: {
    nav: [
      { text: 'Install', link: '/guide/install' },
      { text: 'Configuration', link: '/guide/configuration' },
      { text: 'Architecture', link: '/architecture/00-overview' },
      { text: 'Decisions', link: '/adr/' },
    ],
    sidebar: [
      {
        text: 'Guide',
        items: [
          { text: 'Install', link: '/guide/install' },
          { text: 'Configuration reference', link: '/guide/configuration' },
          { text: 'Charts', link: '/guide/charts' },
          { text: 'Data sources', link: '/guide/data-sources' },
          { text: 'Importing candles', link: '/guide/importing' },
          { text: 'Alerts', link: '/guide/alerts' },
          { text: 'Performance budgets', link: '/perf' },
          { text: 'Accessibility', link: '/accessibility' },
        ],
      },
      { text: 'Product', collapsed: true, items: pages('product') },
      { text: 'Architecture', collapsed: true, items: pages('architecture') },
      { text: 'Decisions', collapsed: true, items: [{ text: 'Index', link: '/adr/' }, ...pages('adr')] },
      { text: 'Engineering', collapsed: true, items: pages('engineering') },
      { text: 'Design', collapsed: true, items: pages('design') },
      { text: 'Security', collapsed: true, items: pages('security') },
      { text: 'Spikes', collapsed: true, items: pages('spikes') },
    ],
    search: { provider: 'local' },
    editLink: { pattern: `${repo}/edit/main/docs/:path`, text: 'Edit this page on GitHub' },
    socialLinks: [{ icon: 'github', link: repo }],
  },
});
