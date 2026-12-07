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
direction. Every line colour sits at least 40° of hue from all four, in both themes.
The ink is left out: it draws the price itself in line and area charts
(`--chart-line`), which carry no direction.

People with protanopia or deuteranopia, who are the ones choosing the colour-vision
palette, see little more than a blue–yellow axis and lightness. A gold that is plainly
not orange in normal vision can be the same colour as the cvd orange to them. So the
lines are also told apart by lightness. In the light theme there is room for only one
yellow, a dark olive: a brighter one meets the cvd orange or the green, so the bright
slot is a pink there.

| Token | Light | | Dark | |
|---|---|---|---|---|
| `--chart-series-1` | `#6e37c3` | violet | `#b9a5ff` | violet |
| `--chart-series-2` | `#5a5005` | olive | `#e1cd4b` | gold |
| `--chart-series-3` | `#0f7d87` | cyan | `#3ccddc` | cyan |
| `--chart-series-4` | `#a01996` | magenta | `#e65fb9` | magenta |
| `--chart-series-5` | `#dc0aaa` | pink | `#91820a` | olive |
| `--chart-series-6` | `#552369` | plum | `#965faf` | plum |

Each indicator takes the next colour, and all its outputs share it: a channel
(Bollinger, Keltner, Donchian) draws its middle line at 2 px and its bands at 1 px.
Levels such as RSI's 70 and 30 stay in the chart's muted text colour.

A bar the source cannot provide (an unrecoverable gap) is marked by a full-height band
one bar wide in a neutral grey, `--chart-gap` (`#8c9198` light, `#646b73` dark): grey,
so it carries no direction and is not taken for a line, and at least 3:1 against the
chart background, as a chart mark.

`pnpm check:contrast` checks every line colour, in both themes and all three up/down
palettes:

- at least 3:1 against the chart background;
- at least 0.10 apart in OKLab from the up and down colours and from the price line in
  normal vision, and 0.07 from up and down under simulated protanopia and deuteranopia;
- at least 0.10 apart from every other line colour in normal vision, and 0.05 under
  simulation.

The simulation applies the Machado, Oliveira and Fernandes (2009) matrices at full
severity in linear RGB. 0.10 in OKLab is a clearly different colour, not a shade. A
luminance ratio between two line colours would not say whether they look different:
two hues can share a luminance.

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
