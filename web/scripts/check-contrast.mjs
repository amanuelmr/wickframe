#!/usr/bin/env node
// SPDX-License-Identifier: AGPL-3.0-only
//
// WCAG 2.2 contrast check for tokens.css, and a check that indicator colours stay apart. Parses each theme/palette block, resolves the
// effective tokens (base → theme → palette), and checks every pair the UI actually uses.
// Exit code 1 on any failure, so it can run in CI (`pnpm check:contrast`).
//
// Usage: node check-contrast.mjs [path/to/tokens.css]

import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

const file = process.argv[2] ?? fileURLToPath(new URL('../src/ui/tokens.css', import.meta.url));
const css = readFileSync(file, 'utf8').replace(/\/\*[\s\S]*?\*\//g, '');

function block(selector) {
  const i = css.indexOf(`${selector} {`);
  if (i < 0) throw new Error(`missing block: ${selector}`);
  const body = css.slice(css.indexOf('{', i) + 1, css.indexOf('}', i));
  return Object.fromEntries(
    [...body.matchAll(/(--[\w-]+):\s*([^;]+);/g)].map((m) => [m[1], m[2].trim()]),
  );
}

const base = block(':root');
const dark = block(':root[data-theme="dark"]');
const variants = {
  'light / default': base,
  'dark / default': { ...base, ...dark },
  'light / east-asia': { ...base, ...block(':root[data-palette="east-asia"]') },
  'dark / east-asia': {
    ...base,
    ...dark,
    ...block(':root[data-theme="dark"][data-palette="east-asia"]'),
  },
  'light / cvd': { ...base, ...block(':root[data-palette="cvd"]') },
  'dark / cvd': { ...base, ...dark, ...block(':root[data-theme="dark"][data-palette="cvd"]') },
};

function lum(hex) {
  const m = /^#([0-9a-f]{6})$/i.exec(hex);
  if (!m) throw new Error(`not a 6-digit hex colour: ${hex}`);
  const [r, g, b] = [0, 2, 4].map((i) => {
    const c = Number.parseInt(m[1].slice(i, i + 2), 16) / 255;
    return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}
const ratio = (a, b) => {
  const [x, y] = [lum(a), lum(b)].sort((p, q) => q - p);
  return (x + 0.05) / (y + 0.05);
};

// Protan and deutan vision, simulated in linear RGB with the Machado 2009 matrices at severity 1.0.
const VISION = {
  normal: undefined,
  protan: [
    [0.152286, 1.052583, -0.204868],
    [0.114503, 0.786281, 0.099216],
    [-0.003882, -0.048116, 1.051998],
  ],
  deutan: [
    [0.367322, 0.860646, -0.227968],
    [0.280085, 0.672501, 0.047413],
    [-0.01182, 0.04294, 0.968881],
  ],
};

// Distance in OKLab, where equal steps look about equally different.
function oklab(hex, vision) {
  let rgb = [0, 2, 4].map((i) => {
    const c = Number.parseInt(hex.slice(1 + i, 3 + i), 16) / 255;
    return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  });
  if (vision)
    rgb = vision.map((row) =>
      Math.min(1, Math.max(0, row[0] * rgb[0] + row[1] * rgb[1] + row[2] * rgb[2])),
    );
  const [r, g, b] = rgb;
  const l = Math.cbrt(0.4122214708 * r + 0.5363325363 * g + 0.0514459929 * b);
  const m = Math.cbrt(0.2119034982 * r + 0.6806995451 * g + 0.1073969566 * b);
  const s = Math.cbrt(0.0883024619 * r + 0.2817188376 * g + 0.6299787005 * b);
  return [
    0.2104542553 * l + 0.793617785 * m - 0.0040720468 * s,
    1.9779984951 * l - 2.428592205 * m + 0.4505937099 * s,
    0.0259040371 * l + 0.7827717662 * m - 0.808675766 * s,
  ];
}
const distance = (a, b, vision) =>
  Math.hypot(...oklab(a, vision).map((v, i) => v - oklab(b, vision)[i]));

const SERIES = [1, 2, 3, 4, 5, 6].map((i) => `--chart-series-${i}`);

// [foreground, background, minimum]: 4.5 for text (1.4.3), 3 for UI parts and chart marks (1.4.11).
const PAIRS = [
  ['--foreground', '--background', 4.5],
  ['--foreground', '--surface', 4.5],
  ['--foreground', '--surface-raised', 4.5],
  ['--muted-foreground', '--background', 4.5],
  ['--muted-foreground', '--surface', 4.5],
  ['--up', '--surface', 4.5],
  ['--down', '--surface', 4.5],
  ['--up', '--background', 4.5],
  ['--down', '--background', 4.5],
  ['--warning', '--surface', 4.5],
  ['--warning', '--background', 4.5],
  ['--danger', '--surface', 4.5],
  ['--accent-foreground', '--accent', 4.5],
  ['--accent', '--surface', 3],
  ['--accent', '--background', 3],
  ['--border-strong', '--surface', 1.5], // decorative separator, not a WCAG requirement
  ['--chart-text', '--chart-background', 4.5],
  ['--chart-up', '--chart-background', 3],
  ['--chart-down', '--chart-background', 3],
  ['--chart-line', '--chart-background', 3],
  ['--chart-gap', '--chart-background', 3],
  ...SERIES.map((s) => [s, '--chart-background', 3]),
];

// [a, b, vision, minimum]: colours that must look apart in OKLab, so an indicator line is never
// read as up or down, nor as the price line or another indicator. 0.1 is a clearly different
// colour, not a shade; simulated vision loses most of the red–green axis, so it gets less.
const APART = [
  ...SERIES.flatMap((s) => [
    ...['--chart-up', '--chart-down'].flatMap((d) => [
      [s, d, 'normal', 0.1],
      [s, d, 'protan', 0.07],
      [s, d, 'deutan', 0.07],
    ]),
    [s, '--chart-line', 'normal', 0.1],
  ]),
  ...SERIES.flatMap((s, i) =>
    SERIES.slice(i + 1).flatMap((t) => [
      [s, t, 'normal', 0.1],
      [s, t, 'protan', 0.05],
      [s, t, 'deutan', 0.05],
    ]),
  ),
];

let failures = 0;

// The OS-preference dark block duplicates [data-theme="dark"]; they must not drift apart.
const osDark = block(':root:not([data-theme])');
for (const [k, v] of Object.entries(dark)) {
  if (k !== 'color-scheme' && osDark[k] !== v) {
    failures++;
    console.log(
      `FAIL prefers-color-scheme block: ${k} is ${osDark[k] ?? 'missing'}, [data-theme="dark"] has ${v}`,
    );
  }
}

for (const [name, t] of Object.entries(variants)) {
  for (const [fg, bg, min] of PAIRS) {
    const r = ratio(t[fg], t[bg]);
    if (r < min) {
      failures++;
      console.log(`FAIL ${name.padEnd(18)} ${fg} on ${bg}: ${r.toFixed(2)} < ${min}`);
    }
  }
  for (const [a, b, vision, min] of APART) {
    const d = distance(t[a], t[b], VISION[vision]);
    if (d < min) {
      failures++;
      console.log(
        `FAIL ${name.padEnd(18)} ${a} and ${b}, ${vision}: ${d.toFixed(3)} apart < ${min}`,
      );
    }
  }
}
const checks = Object.keys(variants).length * (PAIRS.length + APART.length);
console.log(
  failures ? `${failures} of ${checks} checks failed` : `all ${checks} contrast checks pass`,
);
process.exit(failures ? 1 : 0);
