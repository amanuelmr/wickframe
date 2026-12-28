# Importing candles

Import fills in history a source cannot give: Kraken keeps only its newest 720
bars, and some markets, such as FX, have no source yet. An import loads the bars
of one file into one timeframe of one instrument (FR-DATA-10).

* Import into an instrument a source already has, such as `kraken:XBTUSD`, to
  give it older bars.
* Import into `csv:` and a symbol, such as `csv:EURUSD`, to make an instrument
  that no source has. It trades around the clock in UTC, and its price step comes
  from the most decimals the file's prices use.

Only admins import, since an instrument's bars are the same for every user.

## Three ways to import

**In the UI.** Open **Settings → Sources → Import candles from a file**, or the
link the chart shows when a source has no older bars. Pick the file, the
instrument, the timeframe of its bars and its layout. Wickframe checks the
whole file and shows its first bars, its range and any bad rows before it
writes anything. Then you import it, or discard it.

**From the command line**, against the configured database:

```bash
wickframe import csv XBTUSD_60.csv --instrument kraken:XBTUSD --tf 1h --layout kraken
wickframe import csv EURUSD_1h.csv --instrument csv:EURUSD --tf 1h --check
```

`--check` reports what the file holds and imports nothing. `--skip-bad` imports
the good rows of a file with bad ones.

**Over the API**, with an admin's session or token
([API §2](../architecture/09-api.md#2-resources-v1-overview)):

1. `POST /api/v1/candle-imports`, a `multipart/form-data` body with `file`,
   `instrument`, `tf` and `layout`, uploads the file and checks it. It returns
   the import, `checked`, with its `report`.
2. `POST /api/v1/candle-imports/{id}:start`, with `{"skipBad": false}`, queues it.
3. `GET /api/v1/candle-imports/{id}` gives its `status` (`queued`, `running`,
   `done` or `failed`) and the bars `written` so far.

`DELETE /api/v1/candle-imports/{id}` discards one that has not started. An
import left unstarted for an hour is dropped. Imports run one at a time, and
each started import is recorded in the audit log as `candle_import`.

In server mode a file is at most `server.maxImportMB` MiB, 1024 by default
([configuration](configuration.md)); personal mode takes any size.

## Layouts

Every layout can come as a CSV or as a ZIP that holds exactly one CSV. Numbers
are plain decimals, with an optional exponent, such as `0.00001234` or
`1.234e-5`. `NaN`, `Inf`, hex and digit separators such as `1_000` are refused.

### Wickframe CSV

The format to write when converting data from anywhere else.

```csv
time,open,high,low,close,volume
2025-06-02T00:00:00Z,1.13512,1.14190,1.13470,1.14120,81234
2025-06-03T00:00:00Z,1.14120,1.14530,1.13650,1.13700,79410
```

* The first line names the columns, in any order. `time`, `open`, `high`,
  `low`, `close` and `volume` are required; `quote_volume` and `trades` are
  optional, and may be empty on a row. Any other column is an error, so a typo
  is not silently ignored.
* `time` is the bar's **open** time: RFC 3339 with an offset, such as
  `2025-06-02T00:00:00Z`, or Unix milliseconds.
* Fields are separated by commas, with double quotes as in RFC 4180. A byte
  order mark is ignored.

### Binance bulk klines

The kline files of [data.binance.vision](https://data.binance.vision), such as
`BTCUSDT-1h-2025-06.zip`, unchanged: 12 columns, with or without the
`open_time` header line Binance adds to some files. Open times in microseconds,
as in spot files from 2025 on, are read as such. The close time and the last
column are not used.

### Kraken OHLCVT

The files of Kraken's downloadable OHLCVT history, such as `XBTUSD_60.csv`: no
header, and the columns time in Unix seconds, open, high, low, close, volume and
trades.

## What is checked

A file is read twice: once to check every row, and once, after you start, to
write the bars. A bad row is reported with its line number and why:

* a line that cannot be read, or has the wrong number of fields;
* a bar at the same time as the line before, or older than it: bars must be
  oldest first;
* a time that is not the open of a bar of the timeframe: intraday bars open at
  a whole multiple of the timeframe since the Unix epoch, daily bars at UTC
  midnight, weekly bars on Monday, monthly bars on the 1st;
* a bar that has not closed yet;
* a price or volume that is not a finite number, a high below the open or close,
  a low above them, or a negative volume.

A file with any bad row imports nothing unless you choose to skip the bad rows.
The report lists the first 100.

## How imported bars and a source's bars meet

An imported bar is never replaced by a source's bar for the same time, so
history a source loads later, or its corrections, cannot overwrite the file.
Importing again replaces earlier bars, imported or not, at the times the new
file has. The rule is in [market data §6.1](../architecture/04-market-data.md#61-imported-candles).

Bars missing from a file stay missing. Wickframe does not fill them in or join
them to the source's history: a hole in the file shows as a hole on the chart.
Where the file overlaps the source's depth, the source's bars fill the file's
holes.

An import loads one timeframe. Timeframes Wickframe derives from it, such as 4h
from 1h, are not built from imported bars yet, so import each timeframe you
chart.

## Splits and dividends

Charts can show prices adjusted for splits, or for splits and dividends
([charts](charts.md#adjusted-prices)). Alpaca's splits and cash dividends are
fetched by themselves. For any other instrument, an admin imports them as a CSV:

```csv
ex_date,kind,value
2020-08-31,split,4
2023-03-01,split,0.1
2024-05-10,dividend,0.25
```

`ex_date` is the first trading day without the action, as `YYYY-MM-DD`. A split's
`value` is the shares after one share before: 4 for a 4-for-1 split, 0.1 for a
1-for-10 reverse split. A dividend's is the cash per share, in the instrument's
currency. The file replaces the instrument's actions, so it lists all of them; a
bad row refuses the whole file and names its line.

Import it over the API with `POST /api/v1/instruments/{key}/corporate-actions:import`,
a `multipart/form-data` body with `file`; `GET /api/v1/instruments/{key}/corporate-actions`
lists an instrument's actions. Each import is recorded in the audit log as
`corporate_actions_import`. For an instrument whose source provides actions, the
source's replace the file's when they are next fetched, twice a day.

Stored bars stay as imported or fetched: adjustment happens as bars are read.

## Exporting candles

**Export data** above the chart downloads its instrument and timeframe's stored
bars, the visible ones or all of them, as a Wickframe CSV, which imports back as
it is, or as Parquet (FR-DATA-15). Any signed-in user can export, and the file
holds raw bars, as stored, whatever adjustment the chart shows.

Over the API, `GET /api/v1/candles:export?instrument=…&tf=…&format=csv` streams
them, oldest first; `from` and `to`, Unix ms and both inclusive, limit the range,
and `format=parquet` gives Parquet. Only stored bars are exported: scroll a chart
back or import a file to store older ones. An export of more than
`server.maxExportBars` bars, 5,000,000 by default ([configuration](configuration.md)),
is refused; export it in parts with `from` and `to`.

The Parquet file has the columns `time` (a millisecond UTC timestamp), `open`,
`high`, `low`, `close` and `volume`, and `quote_volume` and `trades`, which are
null where the source gave none. It is written with
[parquet-go](https://github.com/parquet-go/parquet-go) (Apache-2.0) and
compressed with Zstandard.
