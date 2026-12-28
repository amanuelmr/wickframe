# Alpaca fixtures

Synthetic. Every price, volume, trade count and identifier here is made up;
nothing was recorded from Alpaca (14-quality §4, ADR-0006 rule 6).

The files follow the wire format in Alpaca's market data and trading API
documentation, read on 2026-12-25, and the corporate actions on 2026-12-28:

| File | Format |
|---|---|
| `assets.json` | `GET /v2/assets?status=active&asset_class=us_equity` response, trimmed to five assets: two tradable on exchanges, one on OTC, one not tradable, and one ETF, which Alpaca does not mark |
| `bars_daily.json` | `GET /v2/stocks/bars?timeframe=1Day` response: daily bars opening at New York midnight, the last of a day still trading, and no next page |
| `corporate_actions.json` | `GET /v1/corporate-actions?types=forward_split,reverse_split,cash_dividend` response: a forward split, a reverse split, a dividend and a dividend with a zero rate, and no next page |
| `stream.jsonl` | Stock stream messages after subscribing to AAPL's daily bars, one per line: the subscription, two updates of one day and the first of the next |
| `stream_minutes.jsonl` | Stock stream messages after subscribing to AAPL's bars and updated bars: a pre-market minute, a minute bar, its update after a late trade, and the next minute |
| `error_auth.json` | The answer to an authentication with a wrong key |
| `error_symbol_limit.json` | The answer to a subscription past the plan's symbol limit |

The tests generate longer bar series in the same format.
