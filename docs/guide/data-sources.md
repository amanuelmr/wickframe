# Data sources

Wickframe charts market data from the sources you add, each through its official
API ([ADR-0006](../adr/0006-bring-your-own-market-data.md)). It does not resell or
redistribute data: each source's terms apply to you.

| Connector | Account | History | Notes |
|---|---|---|---|
| `binance` | None | Back to the listing | The default. Binance blocks some countries, the US among them. |
| `kraken` | None | The newest 720 bars of each timeframe | Older bars can be [imported from Kraken's files](importing.md). |
| `coinbase` | None | Back to the listing | Live 1m bars are built from trades. |
| `bybit` | None | Back to the listing | Spot pairs, or USDT and USDC perpetuals, per source. Bybit blocks some countries, the US among them. |
| `okx` | None | Recent years | Spot pairs and USDT and USDC perpetual swaps. OKX blocks some countries; US residents use OKX US, which this connector does not cover. |
| `alpaca` | An API key, free | As far back as Alpaca serves | US stocks and ETFs. The free plan has the IEX exchange's trades only. |
| `oanda` | A token, free with a practice account | As far back as OANDA serves | Currency pairs, Sunday 17:00 to Friday 17:00 New York. Live 1m bars are built from prices. |
| `fake` | None | Generated | An offline demo market, for trying Wickframe without a network. Its `instruments` setting lists DEMO and up to 999 more (DEMO002 on), for load tests. |

Each source's limits, timeframes and terms are in
[market data §3](../architecture/04-market-data.md#3-built-in-connector-plan).

## Adding and managing sources

Sources are stored in the database and managed under **Settings → Sources**, or
through `/api/v1/sources` ([API §2](../architecture/09-api.md#2-resources-v1-overview)).
Adding, disabling, enabling or deleting one takes effect without a restart.
Deleting a source that watchlists or layouts use asks first, and keeps its
stored candles.

On the first start, the `sources` key (`--sources`, default `binance`) stores one
source per connector it names. On any later start the stored sources are the
configuration, and `--sources` is ignored with a warning. To start somewhere
Binance is not available, or offline:

```bash
wickframe serve --sources kraken
wickframe serve --sources fake
```

A source that cannot be reached shows as an error, with the error and when it
retries, and the server keeps trying with backoff
([deployment §2.3](../architecture/13-deployment.md#23-data-sources-and-the-secret-key)).

## US stocks with Alpaca

[Alpaca](https://alpaca.markets) gives market data to anyone with an account, and a
paper trading account is free and needs no funding. In Alpaca's dashboard, create an
API key for the paper account, then add an Alpaca source with the key ID and secret.
The secret is stored encrypted and never shown again; the form shows its last four
characters.

| Setting | Values |
|---|---|
| Feed | `iex`, the default and the only one on the free plan; `sip`, every US exchange, on a paid plan |
| Account of the key | `paper`, the default, or `live`, for a key of a live trading account |
| Extended hours | `off`, the default: bars from 09:30 to 16:00 New York; `on`: from 04:00 to 20:00 |

Limits of the free plan:

* **IEX only.** Bars hold the IEX exchange's trades, not every US exchange's, so
  volumes are lower than the consolidated tape's and quiet stocks have minutes
  without a bar. Charts say "IEX only" beside the freshness.
* **30 symbols at once.** A symbol streamed for charts or alerts counts once,
  whatever its timeframes. Past 30 the source shows an error saying so until
  some close.
* **One connection per key.** Alpaca refuses a second one with the same key.
* **200 requests a minute.** Loading history pauses when Alpaca says so, and goes on.

Alpaca's [terms and conditions](https://s3.amazonaws.com/files.alpaca.markets/disclosures/library/TermsAndConditions.pdf)
cover your account and the data you get with its key. Wickframe calls Alpaca's
API with your key and keeps the bars in your own database; it does not pass them
on to anyone.

Wickframe also reads the splits and cash dividends of Alpaca's corporate actions,
twice a day for a stock charted with adjusted prices
([charts](charts.md#adjusted-prices)). Bars are always fetched raw.

Weekends, nights and NYSE holidays are not gaps, and alerts on stocks do not
wait over them. Extended hours apply to the whole source, so charts and alerts
always use the same bars.

## Crypto perpetuals with Bybit and OKX

Bybit and OKX serve their market data without an account. A Bybit source reads
one market, chosen by its `market` setting: `spot`, the default, or `linear`, the
perpetuals settled in USDT or USDC. Symbols are Bybit's, such as `BTCUSDT` in
either. An OKX source reads both: `BTC-USDT` is the pair and `BTC-USDT-SWAP` the
perpetual. The volume of a perpetual's bar is in the base currency, as for a
pair.

Days, weeks and months open at 00:00 UTC on both. Bybit and OKX refuse some
countries; a source there shows an error saying the source is not available in
this region, and does not retry.

Each exchange's terms cover the data: Bybit's
[terms of service](https://www.bybit.com/en/help-center/article/Terms-of-Service)
and the [OKX API agreement](https://www.okx.com/help/okx-api-agreement).

## Currencies with OANDA

[OANDA](https://www.oanda.com) serves prices to account holders, and a practice
account is free. In OANDA's account settings, generate a personal access token,
then add an OANDA source with it. The token is stored encrypted and never shown
again.

| Setting | Values |
|---|---|
| Account the token belongs to | `practice`, the default, or `live` |
| Account ID | The account whose instruments to list; empty takes the token's first |

The source lists the account's currency pairs, such as `EUR_USD`; its metals and
CFDs keep other hours and are left out. Bars are midpoints of the bid and ask.
Hours of 2h and longer count from 17:00 New York, and a day runs from 17:00 to
17:00, labelled with the date it ends on. Weekends,
from Friday 17:00 to Sunday 17:00 New York, are not gaps, and alerts on currency
pairs do not wait over them.

OANDA streams prices, not candles, so live 1m bars are built from at most four
prices a second: their volume counts those prices, not every tick, and they can
miss a high or low between two of them. OANDA asks
for at most 100 requests a second and 2 new connections a second, and allows 20
streams per IP address.

OANDA's [legal documents](https://www1.oanda.com/resources/legal/) for your
country cover your account and its data.

## Credentials and the secret key

A source's credentials, for the sources that need an account, are encrypted with
the secret key ([security §5](../architecture/11-security.md#5-secrets-at-rest)).
Back the key up with the database: without it, stored credentials cannot be read,
and those sources start in error until their credentials are entered again.
The [configuration reference](configuration.md) says where the key comes from.
