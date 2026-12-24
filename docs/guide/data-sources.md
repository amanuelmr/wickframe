# Data sources

Wickframe charts market data from the sources you add, each through its official
API ([ADR-0006](../adr/0006-bring-your-own-market-data.md)). It does not resell or
redistribute data: each source's terms apply to you.

| Connector | Account | History | Notes |
|---|---|---|---|
| `binance` | None | Back to the listing | The default. Binance blocks some countries, the US among them. |
| `kraken` | None | The newest 720 bars of each timeframe | Older bars can be imported from CSV once import lands. |
| `coinbase` | None | Back to the listing | Live 1m bars are built from trades. |
| `fake` | None | Generated | An offline demo market, for trying Wickframe without a network. |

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

## Credentials and the secret key

A source's credentials, for the sources that need an account, are encrypted with
the secret key ([security §5](../architecture/11-security.md#5-secrets-at-rest)).
Back the key up with the database: without it, stored credentials cannot be read,
and those sources start in error until their credentials are entered again.
The [configuration reference](configuration.md) says where the key comes from.
