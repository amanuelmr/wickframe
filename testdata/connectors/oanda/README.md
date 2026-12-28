# OANDA fixtures

Synthetic. Every price, volume, account ID and instrument setting here is made
up; nothing was recorded from OANDA (14-quality §4, ADR-0006 rule 6).

The files follow the wire format in OANDA's v20 REST documentation, read on
2026-12-28, with `Accept-Datetime-Format: UNIX`, so times are seconds with
nine decimals:

| File | Format |
|---|---|
| `accounts.json` | `GET /v3/accounts` response: the token's accounts |
| `instruments.json` | `GET /v3/accounts/{id}/instruments` response: two currency pairs, a metal and a CFD |
| `candles_m1.json` | `GET /v3/instruments/{instrument}/candles?price=M&granularity=M1` response: two complete minutes and the forming one (`complete` false) |
| `candles_d.json` | The same for `granularity=D`: days opening at 17:00 New York, 22:00 UTC in winter, the last still forming |
| `error_401.json` | Body of a request with a bad token |
| `error_400.json` | Body of a request for an unknown instrument |
| `error_429.json` | Body of a request over the rate limit; its text is a stand-in |
| `pricing_stream.jsonl` | `GET /v3/accounts/{id}/pricing/stream` lines: the snapshot price of EUR_USD from before the first minute, a heartbeat, two prices in the first minute, the heartbeat that passes its end plus 2 s, then a price in the next minute |
