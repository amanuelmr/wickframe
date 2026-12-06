# Kraken fixtures

Synthetic. Every price, volume, trade count and identifier here is made up;
nothing was recorded from Kraken (14-quality §4, ADR-0006 rule 6).

The files follow the wire format in Kraken's spot API documentation and of
its live public endpoints, read on 2026-12-06:

| File | Format |
|---|---|
| `asset_pairs.json` | `GET /0/public/AssetPairs?assetVersion=1` response, trimmed to three pairs: two online and one `cancel_only` |
| `ohlc.json` | `GET /0/public/OHLC` response: rows of time (s), open, high, low, close, vwap, volume, count; a minute without trades as Kraken fills it (count 0), then the forming bar last |
| `ohlc_empty.json` | `GET /0/public/OHLC` response holding only the forming bar |
| `error_unknown_pair.json` | Body of a `200` for an unknown pair |
| `error_rate_limit.json` | Body of a `200` when the call counter is exceeded |
| `error_unavailable.json` | Body of a `200` while the service is down |
| `error_lockout.json` | Body of a `200` while the IP is locked out |
| `ohlc_stream.jsonl` | WebSocket v2 messages after subscribing to `ohlc` for BTC/USD at interval 1 without a snapshot, one per line: the status, the acknowledgement, heartbeats, three updates of one bar and the first of the next |
| `subscribe_error.json` | The answer to a subscription to an unknown pair |

The tests generate longer OHLC series in the same format.
