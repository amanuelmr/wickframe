# Accessibility audit, WCAG 2.2 AA

| | |
|---|---|
| **Requirement** | NFR-UX-02 (the M3 exit criterion) |
| **Audited** | 2026-12-31, v0.5.0, Chromium |
| **Routes** | `/` and `/chart/$layoutId`, `/alerts`, `/watchlists`, `/setup`, sign-in, `/settings/{audit,data,import,notifications,password,security,sources,tokens,users}` |

## Automated

[`web/e2e/a11y.spec.ts`](../web/e2e/a11y.spec.ts) runs axe-core with the WCAG 2.0,
2.1 and 2.2 A and AA rules on every route, in the light and dark themes, and fails
the e2e job on any serious or critical violation. It covers these states:

- Personal mode: every route; the layout menu, the watchlist and the alert form
  open on the chart; the chart's data table shown; a drawing selected with its
  position form open; the add-source and add-channel forms open.
- Server mode: setup signed out, and with a wrong token shown; every route signed
  in as an admin; the add-user form; the share dialog; sign-in signed out, and with
  a wrong password shown.

[`web/e2e/keyboard.spec.ts`](../web/e2e/keyboard.spec.ts) tests what axe can't
check from the DOM alone, as the table below says.

## Criteria axe can't settle

| Criterion | Result | How it is met | Tested by |
|---|---|---|---|
| 2.1.1 Keyboard, 2.1.2 No keyboard trap | Pass | Every control is a native button, link, input or select. Tab reaches every one on each route and comes back round. Tab reaches the chart, where the arrow keys pan (Shift for a screen), `+` and `-` zoom and `0` resets the view; a selected drawing takes the arrow keys instead, `Delete` removes it and `Esc` drops the selection. The chart is an `application` named by its instrument and timeframe and described by its keys, so a screen reader passes the keys on. The layout menu is a modal dialog that `Esc` closes, focus going back to its button. | `keyboard.spec.ts`, Tab through every route and pan and zoom the chart; `LayoutMenu.test.tsx` |
| 2.4.7 Focus visible | Pass | No style removes the browser's focus ring; toolbar buttons draw their own 2 px accent outline. | `keyboard.spec.ts`, every focused element has an outline |
| 2.4.11 Focus not obscured (minimum) | Pass | Nothing sticky covers the page. The layout menu, which lay over the chart's controls, is modal, so the controls under it can't take focus. | `keyboard.spec.ts`, every focused element is in view and on top |
| 2.5.7 Dragging movements | Pass | Each drawing and alert line has a **Position** form with its prices and UTC times, which moves it without dragging. An alert's level also changes there. Watchlist rows reorder with Alt+Up/Down as well as by dragging. The chart pans, zooms and resets with the **View** buttons (pan left, pan right, zoom in, zoom out, reset), each a labelled 24 px target, in every chart of a grid. | `DrawingToolbar.test.tsx`; `LiveChart.test.tsx` and `keyboard.spec.ts`, the View buttons |
| 2.5.8 Target size (minimum) | Pass | Controls are 24 by 24 CSS px or have that much space around them. Fixed: the watchlist's remove buttons and the drawing toolbar's Dashed checkbox. | axe `target-size` in every state |
| 1.4.10 Reflow | Pass | At 320 CSS px no screen scrolls sideways: the header and forms wrap. Data tables, exempt as two-dimensional content, scroll sideways in their own box, which takes focus so the keyboard scrolls it. The chart canvas fills the width. | `keyboard.spec.ts`, every route in both modes at 320 px |
| 1.4.12 Text spacing | Pass | With line height 1.5, paragraph spacing 2, letter spacing 0.12 and word spacing 0.16 times the font size, no text is clipped. | `keyboard.spec.ts` |
| 1.4.3 Contrast (minimum), 1.4.11 Non-text contrast | Pass | axe checks the page's text in both themes. The canvas colours, from `web/src/ui/tokens.css`, measured against the chart background: scale text 6.47:1 light and 6.62:1 dark; up candles 3.88:1 and 6.94:1; down candles 4.39:1 and 5.41:1; the line chart 17.79:1 and 14.38:1; the gap band 3.17:1 and 3.33:1. Grid lines are decoration. | axe `color-contrast` in both themes; the canvas by hand |
| 2.3.3 Animation from interactions | Pass | With reduced motion asked for, every animation and transition is cut to 0.01 ms. | `keyboard.spec.ts` |
| 1.1.1 Non-text content, 4.1.2 Name, role, value | Pass | Every chart control has a name (axe checks them). The canvas has a screen-reader description, and **Data table** shows the bars in view as a table, newest first, with a caption and a header for each column and row, and a column for each output of each indicator, formatted as the legend formats it; it follows panning and zooming. | axe `button-name`, `label`, `select-name`; `BarTable.test.tsx`, `LiveChart.test.tsx` |

## Documented exceptions

- The chart has no keyboard-driven crosshair yet, so the readout of a single bar
  is reached through the data table, which holds the same values, rather than by
  moving along the canvas. Planned for M4.
- WebKit and Firefox are not run through axe in CI. The desktop app's webviews
  are checked by hand at each release, a step in the
  [release process](engineering/release-process.md).
