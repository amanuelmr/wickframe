# Brand

| | |
|---|---|
| **Status** | Accepted |
| **Last reviewed** | 2026-12-07 |
| **Related** | [10 Frontend §6](../architecture/10-frontend.md), `web/src/ui/tokens.css` |

Wickframe is a tool people keep open for hours next to their charts. The brand stays
out of the way: black and white, one typeface family, and a mark built from the thing
the product draws.

## 1. The mark

![The mark](brand/mark-light.svg)

A candlestick seen through a frame. The frame is split down the middle, and a single
wick runs through the gap, longer above than below, the way a real wick rarely sits
centred on its body.

It is drawn on a 48-unit grid:

| Part | Value |
|---|---|
| Frame | 38 × 26 units, x 5…43, y 13…39 |
| Frame stroke | 5.5 units, corner radius 8 |
| Gap in the frame | 12 units, centred |
| Wick | 4.6 units wide, rounded ends, y 4…44 (9 above the frame, 5 below) |

Everything is one colour. A lighter wick was tried and dropped: it disappears below
32 px.

The favicon (`brand/favicon.svg`) is a separate drawing fitted to the 16 px pixel grid,
not the mark scaled down. It follows the browser's light or dark preference.

The app icon (`brand/app-icon.svg`) is the mark in `#e4e6e9` on a graphite tile
(`#16181b`), at 70 % of the tile.

## 2. The wordmark

![The lockup](brand/lockup-light.svg)

Lowercase `wickframe` in IBM Plex Sans SemiBold (weight 600), tracked −0.02 em, with
one change: the **i** is split. Its stem runs from the x-height to just below the
baseline, and its dot is stretched into a short bar, so the letter reads as a small
wick. Stem and dot use the stem's own width and the ink colour.

The outlines come from IBM Plex Sans, licensed under the SIL Open Font License 1.1.
The files in `brand/` are outlined, so they need no font to display.

In the lockup the frame's height equals the cap height, and the gap between mark and
word is 330 font units (about half the cap height).

## 3. Using the files

| File | Use |
|---|---|
| `mark-light.svg`, `mark-dark.svg` | The mark on light or dark backgrounds |
| `lockup-light.svg`, `lockup-dark.svg` | Mark and word together: README, docs, about page |
| `wordmark-light.svg`, `wordmark-dark.svg` | The word alone, where the mark is already shown |
| `favicon.svg` | Browser tab (also in `web/public/`) |
| `app-icon.svg` | Anywhere a square, filled icon is needed |
| `social-preview.png` | The repository's social preview (1280 × 640), uploaded in the GitHub settings. `social-preview.svg` is its source |

- **Clear space:** keep at least the wick's overshoot (9 grid units, about a fifth of
  the mark) empty on every side.
- **Minimum size:** the mark at 16 px only as the favicon drawing; otherwise 20 px.
  The lockup at 20 px high; below that use the mark alone.
- Don't recolour, outline, add effects, or set "wickframe" in another typeface. In
  running text the name is written **Wickframe**, capitalised, in the text's own font.

## 4. Colour

The interface is black and white. There is no brand hue: green and red already mean
up and down, the colour-vision palette uses blue and orange, and every other hue
competes with indicator lines. The accent is the text colour itself.

| Token | Light | Dark |
|---|---|---|
| `--foreground` (ink) | `#16181b` | `#e4e6e9` |
| `--background` | `#f6f6f4` | `#0e1013` |
| `--surface` | `#ffffff` | `#14171b` |
| `--muted-foreground` | `#585f67` | `#959ea8` |
| `--accent` | `#16181b` | `#e4e6e9` |
| `--accent-foreground` | `#ffffff` | `#16181b` |
| `--warning` | `#8a6000` | `#ecbd3a` |
| `--danger` | `#b42318` | `#f2706a` |

Up, down and chart colours are in `web/src/ui/tokens.css`. `pnpm check:contrast`
proves every text pair meets WCAG 2.2 AA in both themes and all three up/down
palettes.

### Indicator lines

Indicator lines take the hues the rest of the interface leaves free. Green and red
(hue 26 and 157 in OKLCH) mean down and up, and the colour-vision palette's blue and
orange (252 and 57) mean them too, so a line in any of those would be read as
direction. The palette sits in the gaps: violet, gold, cyan and magenta, each at least
40° of hue from all four in both themes, plus an olive and a plum told apart from gold
and violet by lightness. The ink is left out: it draws the price itself in line and
area charts (`--chart-line`), which carry no direction.

| Token | Light | Dark | Hue |
|---|---|---|---|
| `--chart-series-1` | `#703dc6` | `#ad8dfd` | violet |
| `--chart-series-2` | `#998700` | `#e2cc47` | gold |
| `--chart-series-3` | `#008a99` | `#3bcddc` | cyan |
| `--chart-series-4` | `#a82795` | `#ec71c8` | magenta |
| `--chart-series-5` | `#594d00` | `#948739` | olive |
| `--chart-series-6` | `#542467` | `#9760af` | plum |

Each indicator takes the next colour, and all its outputs share it: a channel
(Bollinger, Keltner, Donchian) draws its middle line at 2 px and its bands at 1 px.
Levels such as RSI's 70 and 30 stay in the chart's muted text colour. The dark values
are lighter, not the same hues inverted.

`pnpm check:contrast` checks each line colour at 3:1 against the chart background, and
checks that each is at least 0.1 apart in OKLab (a clearly different colour, not a
shade) from the up and down colours of all three palettes, from the price line and from
every other line colour, in both themes. A luminance ratio between two line colours would not say
whether they look different: two hues can share a luminance.

The warning colour is a yellow-brown, kept away from the colour-vision palette's
orange so a warning is never confused with "down". Warnings always carry an icon as
well.

## 5. Type

| Role | Face |
|---|---|
| Interface, headings, numbers | IBM Plex Sans (variable, 100–700) |
| Identifiers: symbols, IDs, code | IBM Plex Mono, Regular and Medium |

Plex Sans has tabular figures by default, so prices line up without extra settings.
The fonts are served from the app itself (`web/src/ui/fonts/`), never from a CDN.
They are IBM's own split WOFF2 files, unmodified, with their licence beside them; the
licence reserves the name "Plex", so a modified or re-subset copy would need a
different name.
