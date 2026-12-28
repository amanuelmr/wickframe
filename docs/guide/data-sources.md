# Data sources

Wickframe charts market data from the sources you add, each through its official
API ([ADR-0006](../adr/0006-bring-your-own-market-data.md)). It does not resell or
redistribute data: each source's terms apply to you.

| Connector | Account | History | Notes |
|---|---|---|---|
| `binance` | None | Back to the listing | The default. Binance blocks some countries, the US among them. |
| `kraken` | None | The newest 720 bars of each timeframe | Older bars can be [imported from Kraken's files](importing.md). |
| `coinbase` | None | Back to the listing | Live 1m bars are built from trades. |
| `alpaca` | An API key, free | As far back as Alpaca serves | US stocks and ETFs. The free plan has the IEX exchange's trades only. |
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

## Credentials and the secret key

A source's credentials, for the sources that need an account, are encrypted with
the secret key ([security §5](../architecture/11-security.md#5-secrets-at-rest)).
Back the key up with the database: without it, stored credentials cannot be read,
and those sources start in error until their credentials are entered again.
The [configuration reference](configuration.md) says where the key comes from.
