# Charts

A chart shows one instrument at one timeframe, as candles, bars, a line or an area,
with volume and indicators. It belongs to a layout, which saves everything on it as
you work: the instrument, timeframe, type, scales, indicators and drawings.

## Keyboard and screen readers

Tab reaches the chart. With it focused, the arrow keys pan, a screen at a time with
Shift, `+` and `-` zoom and `0` resets the view; with a drawing selected, the arrow
keys move the drawing instead. The **View** buttons above the chart do the same by
click or tap. **Data table** lists the bars in view, newest first, with each
indicator's values, and follows the chart as it pans and zooms. The [accessibility audit](../accessibility.md) has
the rest.

## Drawing tools

Pick a tool in the toolbar above the chart, then click on the chart to place its
points. Escape cancels a tool before its last point.

| Tool | Points | What it shows |
|---|---|---|
| Trend line, ray, rectangle | 2 | |
| Horizontal line, vertical line, text | 1 | |
| Fibonacci retracement | 2 | Levels 0 to 1 between the two prices, each with its price |
| Parallel channel | 3 | A line through the first two points, a parallel one through the third, and the middle line |
| Fibonacci extension | 3 | Levels 0 to 2.618 of the first leg, measured from the third point |
| Long/short position | 2 | An entry and a target; the stop mirrors the target and can be dragged. Shows the target and stop as a change from the entry in price and percent, and the risk/reward |
| Price range | 2 | The change between the two prices, in price and percent |
| Date range | 2 | The bars and time between the two points, and the change over them in percent |

A position is long when its target is above the entry and short when it is below.

Click a drawing to select it, then drag it or one of its points, or change its
colour, width and dash in the toolbar. The arrow keys move it by one bar or one
price step, ten with Shift, and **Position** in the toolbar moves it to typed prices
and UTC times, as it does an alert line; Delete or Backspace deletes it. A locked drawing can be
selected but not moved or deleted, and a hidden one is not drawn until you show it
again.

Drawings are anchored to time and price, not to the screen, so they stay in place
across reloads, timeframes and scales. They are saved on the server and are part of
an export and a backup.

## Grids

**Grid** above the chart shows two, three or four charts side by side, or four in a
2×2 grid, each with its own instrument, timeframe and indicators. Click a chart to
make it the one the toolbar changes. Under **Sync**, Crosshair and Time range
follow the chart under the pointer in the others, and Symbol and Interval set the
same instrument or timeframe on every chart. The grid is saved with the layout.

## Scales

The Linear, Log and % buttons next to the chart type set the price pane's scale. An
indicator in a pane of its own has its own scale, in its settings. Percent shows
each price as its change from the first bar on screen, so the axis changes as you
pan; drawings, price lines and alert lines keep their prices in every scale.

## Adjusted prices

The price menu next to the scales shows **Raw prices** as the source sent them,
**Split-adjusted** prices, or **Split and dividend-adjusted** prices, for each chart;
the layout keeps it. Adjusted, every bar before a split's ex-date is divided by its
ratio, so a 4-for-1 split no longer shows as a 75% drop, and before a dividend's
ex-date prices are lowered by its share of the close the day before. Indicators are
computed on the bars the chart shows. Splits and dividends come from Alpaca for US
stocks, or from a [file an admin imports](importing.md#splits-and-dividends); an
instrument with none looks the same either way.

Alerts use raw prices, whatever the chart shows, so an alert's level is a price
that traded. When an action takes effect, or new ones are imported, an adjusted
chart loads its bars again.

## Exporting a PNG

**Export PNG** saves the chart as shown, at your screen's pixel density: every pane,
the drawings, the legend, the instrument and time, and the source attribution with
any coverage note, such as Alpaca's IEX-only. The file is named after the symbol,
timeframe and UTC date, such as `BTCUSDT-1h-2026-12-25.png`. It is made in the
browser; nothing is sent to the server.
