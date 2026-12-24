# Alerts

An alert watches one instrument and timeframe and fires when its condition comes
true. The server evaluates alerts on every update, whether or not a browser is
open, and stores each firing in the alert's history
([alert engine](../architecture/07-alerts.md)).

## Making an alert

On the chart, choose **Alert**. The alert takes the chart's instrument and
timeframe, and its condition can use the price or any output of the chart's
indicators, so it fires on the values the chart shows.

| Condition | Fires when |
|---|---|
| crosses above, crosses below, crosses | The subject moves from at or below the other side to above it (or the reverse). Touching the level and then moving through it is one cross; staying on it is none. |
| is above, is below | The subject is above or below a value or another indicator. |
| enters the channel, exits the channel | The subject moves into or out of a range between two values. |
| moves up by, moves down by | The price is at least a percentage above or below the close a number of closed bars back. |

An indicator still warming up has no value, and a condition on it is never true
until it has one.

## When it fires

| Fires | Behaviour |
|---|---|
| Once, then pause | The first time the condition is true; the alert then pauses itself. |
| Once per bar | At most once in each bar, as soon as the condition is true. |
| Once per bar, on its close | Only on closed bars, when the condition is true at the close. Matches the chart once the bar is final. |
| Every time it becomes true | Each time the condition turns true, after it has been false and at least the re-arm time (10 s or more) has passed. |

An alert with an expiry stops at that date. **Alerts** in the header lists your
alerts: pause and resume them, delete them, and open each one's history.
Resuming, or changing what an alert evaluates, starts its evaluation over.

## Outages and restarts

Bars missed while a source was disconnected, or while the server was stopped, are
fetched once the stream is back and evaluated in order. A firing on one of them
is marked **Late** and keeps the bar's time. A restart never repeats a firing,
and never loses one that was stored.

## Notifications and the API

Firings show in each alert's history. Notifications by webhook, email, Telegram,
Discord and ntfy are not built yet.

Programs manage alerts through `/api/v1/alerts`
([API §2](../architecture/09-api.md#2-resources-v1-overview)) with an API token
that has the `alerts` scope. Alerts are included in the export archive.
