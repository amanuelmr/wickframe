# OKX fixtures

Synthetic. Every price, volume, instrument state and connection ID here is
made up; nothing was recorded from OKX (14-quality §4, ADR-0006 rule 6).

The files follow the wire format in OKX's v5 API documentation, read on
2026-12-28:

| File | Format |
|---|---|
| `history_candles.json` | `GET /api/v5/market/history-candles` response: rows of ts, open, high, low, close, vol, volCcy, volCcyQuote and confirm as strings, newest first, the newest still forming (`confirm` "0") |
| `history_candles_swap.json` | The same for a swap, where vol counts contracts and volCcy base units |
| `instruments_spot.json` | `GET /api/v5/public/instruments?instType=SPOT` response: a live pair and a suspended one |
| `instruments_swap.json` | `GET /api/v5/public/instruments?instType=SWAP` response: a linear swap and an inverse one |
| `error_rate_limit.json` | Body of a request over the limit: code 50011 |
| `error_region.json` | Body refusing the country: code 51155 |
| `candle_stream.jsonl` | Business stream messages, one per line: the subscribe event, a pong (plain text), two forming pushes of `candle1m` BTC-USDT, its close (`confirm` "1"), then the next minute forming |
| `subscribe_error.json` | The error event answering a subscribe to an unknown instrument |
