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

To alert on a drawing, select a trend line, ray, horizontal line or rectangle and
choose **Alert** in its toolbar. The price is compared with the line, which a trend
line or ray extends from its first anchor on, or with the rectangle's band from its
left edge on, for entering or exiting it. Moving the drawing moves the alert, which
starts over; deleting the drawing, or its layout, deletes the alert.

An alert on a value shows as a dashed line on its chart. Drag the line to change
the threshold; Ctrl+Z (Cmd+Z on a Mac) puts it back.

## When it fires

| Fires | Behaviour |
|---|---|
| Once, then pause | The first time the condition is true; the alert then pauses itself. |
| Once per bar | At most once in each bar, as soon as the condition is true. |
| Once per bar, on its close | Only on closed bars, when the condition is true at the close. Matches the chart once the bar is final. |
| Every time it becomes true | Each time the condition turns true, after it has been false and at least the re-arm time (10 s or more) has passed. |

Alerts evaluate raw prices, as the source sent them, even when the chart shows
prices [adjusted for splits or dividends](charts.md#adjusted-prices). An alert on an
indicator whose lookback spans a split sees the split's jump.

An alert with an expiry stops at that date. **Alerts** in the header lists your
alerts: pause and resume them, delete them, and open each one's history.
Resuming, or changing what an alert evaluates, starts its evaluation over.

## Outages and restarts

Bars missed while a source was disconnected, or while the server was stopped, are
fetched once the stream is back and evaluated in order. A firing on one of them
is marked **Late** and keeps the bar's time. A restart never repeats a firing,
and never loses one that was stored.

## Notifications

Firings show in each alert's history. To be told elsewhere, add a channel on
the **Notifications** page (linked from the header), where **Send test** tries
it at once, then tick it under **Also notify** when you make the alert. Each
alert's history lists its notifications, with every attempt and **Retry** for
one that failed:

| Channel | What it needs |
|---|---|
| Webhook | An https URL. Wickframe makes a signing secret and shows it once; keep it to verify deliveries. Extra headers are optional. |
| Email | An SMTP server, port, sender and recipient; a username and password if it asks for them. STARTTLS by default, or `tls` for implicit TLS. `insecure` (plaintext) is for a relay that needs no password. |
| Telegram | A bot token from @BotFather and the chat ID. |
| Discord | A channel's webhook URL. |
| ntfy | The server URL and topic; a token for a protected topic. |

**Send test** sends a message at once and shows how the receiver answered. A
failed delivery is tried again after 10 s, 30 s, 2 min and so on, up to 9 times
over about 11 hours, or when the receiver's `Retry-After` says. Answers such as
404 or 401 mean the channel is set up wrongly: those are not retried, and the
channel shows the problem until a delivery succeeds. The **Deliveries** tab
lists every delivery with its attempts, and **Retry** sends a failed one again.

An alert's **message** is a Go template, such as
`{{.Alert.Name}}: {{.Instrument}} at {{num .Price}}`, with `.Timeframe`,
`.Values.rsi` (an indicator output by its ID), `.Time`, `.Late` and `.URL`, and
the functions `num`, `fixed` (digits, value) and `utc`. Messages are sent as
plain text.

In server mode, channels may only reach public addresses. An administrator can
allow hosts on the local network with
[`notify.allowPrivateHosts`](configuration.md). In personal mode, addresses on
the local network are allowed; loopback needs the same setting.

### Verifying webhooks

Deliveries follow [Standard Webhooks](https://www.standardwebhooks.com/). Each
has a `webhook-id`, the same on every retry, so drop one you have seen; a
`webhook-timestamp` in Unix seconds, which should be within 5 minutes of your
clock; and a `webhook-signature`, `v1,` and the base64 HMAC-SHA256 of
`{id}.{timestamp}.{body}` keyed with the secret's base64-decoded part after
`whsec_`. Libraries exist for many languages; by hand:

```go
func verify(secret, id, ts, sig string, body []byte) bool {
	key, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, "whsec_"))
	t, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || math.Abs(float64(time.Now().Unix()-t)) > 300 {
		return false
	}
	mac := hmac.New(sha256.New, key)
	fmt.Fprintf(mac, "%s.%s.%s", id, ts, body)
	want := "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
	for _, s := range strings.Fields(sig) {
		if hmac.Equal([]byte(s), []byte(want)) {
			return true
		}
	}
	return false
}
```

```python
import base64, hashlib, hmac, time

def verify(secret, msg_id, ts, sig, body: bytes) -> bool:
    if abs(time.time() - int(ts)) > 300:
        return False
    key = base64.b64decode(secret.removeprefix("whsec_"))
    mac = hmac.new(key, f"{msg_id}.{ts}.".encode() + body, hashlib.sha256)
    want = "v1," + base64.b64encode(mac.digest()).decode()
    return any(hmac.compare_digest(s, want) for s in sig.split())
```

```js
import { createHmac, timingSafeEqual } from "node:crypto";

function verify(secret, id, ts, sig, body) {
  if (Math.abs(Date.now() / 1000 - Number(ts)) > 300) return false;
  const key = Buffer.from(secret.replace(/^whsec_/, ""), "base64");
  const want = Buffer.from(
    "v1," + createHmac("sha256", key).update(`${id}.${ts}.${body}`).digest("base64"),
  );
  return sig.split(" ").some((s) => {
    const got = Buffer.from(s);
    return got.length === want.length && timingSafeEqual(got, want);
  });
}
```

The body is a JSON event: `type` is `alert.fired`, `version` 1, with `id` (the
`webhook-id`), `alert` (`id`, `name`), `instrument`, `timeframe`, `price`,
`values`, `barTime`, `firedAt`, `late`, `message` and `url`. Its
[JSON Schema](/schemas/webhook-event-v1.json) covers every event type.

### Data source events

A webhook can also tell you when a data source goes down and comes back: put
`source.down,source.up` in its events setting. Only an admin can set it, since
sources are shared. Wickframe checks every 15 seconds and sends `source.down`
with the source's `state` and `error` when it fails or its streams keep
failing, and `source.up` once it has stayed connected for a minute, so a
source that keeps dropping sends one pair, not a stream of them; both have `occurredAt` and
`source` (`slug`, `name`, `connector`). They are retried and listed with the
other deliveries ([API §10](../architecture/09-api.md#10-outbound-events-webhooks)).

## The API

Programs manage alerts through `/api/v1/alerts`, and channels and deliveries
through `/api/v1/notification-channels` and `/api/v1/notification-deliveries`
([API §2](../architecture/09-api.md#2-resources-v1-overview)), with an API token
that has the `alerts` scope. Alerts are included in the export archive without
their channels, which hold secrets.
