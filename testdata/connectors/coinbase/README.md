# Coinbase fixtures

Synthetic. Every price, size, trade ID and time here is made up; nothing was
recorded from Coinbase (14-quality §4, ADR-0006 rule 6).

The files follow the wire format of Coinbase's Advanced Trade API, as its
documentation describes it and its live public endpoints answer, read on
2026-12-06:

| File | Format |
|---|---|
| `products.json` | `GET /api/v3/brokerage/market/products?product_type=SPOT` response, trimmed to three products: online, cancel-only and delisted |
| `candles.json` | `GET /api/v3/brokerage/market/products/{id}/candles` response, newest first, with no candle for a minute without trades |
| `candles_empty.json` | The same for a range without trades |
| `error_unknown_product.json` | Body of the `400` for an unknown product |
| `error_429.json` | Body of a `429`; Coinbase does not document it, so it takes the shape of its other errors |
| `market_trades_stream.jsonl` | WebSocket messages after subscribing to `heartbeats` and to `market_trades` for BTC-USD, one per line: the trades snapshot, newest first, then the subscriptions answer, heartbeats, and updates whose trades come newest first, several at the same time, and a trade for the closing minute that arrives within the grace and one that arrives after it closed |

The tests generate longer candle series in the same format.
