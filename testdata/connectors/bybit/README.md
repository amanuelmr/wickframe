# Bybit fixtures

Synthetic. Every price, volume, symbol status and connection ID here is made
up; nothing was recorded from Bybit (14-quality §4, ADR-0006 rule 6).

The files follow the wire format in Bybit's v5 API documentation, read on
2026-12-28:

| File | Format |
|---|---|
| `kline.json` | `GET /v5/market/kline` response: rows of start, open, high, low, close, volume and turnover as strings, newest first, the newest still forming |
| `instruments_spot.json` | `GET /v5/market/instruments-info?category=spot` response: one page with a trading pair and one not yet trading |
| `instruments_linear.json` | `GET /v5/market/instruments-info?category=linear` first page: a perpetual and a dated future, with a `nextPageCursor` |
| `instruments_linear_2.json` | The last page after that cursor: one more perpetual and an empty cursor |
| `error_rate_limit.json` | Body of a request over the limit: `retCode` 10006 |
| `error_region.html` | The page a 403 carries when Bybit refuses the country; its markup is not documented, so this is a stand-in |
| `kline_stream.jsonl` | Public stream messages on `/v5/public/spot`, one per line: the subscribe answer, a pong, two forming updates of `kline.1.BTCUSDT`, its close (`confirm` true), then the next minute forming |
| `subscribe_failed.json` | A subscribe answer with `success` false; the documentation shows only successes, so the message is a stand-in |
