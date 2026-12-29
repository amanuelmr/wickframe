# Sharing layouts and watchlists

In server mode, the owner of a layout or a watchlist can share it with other
users of the same server (FR-USER-05). Personal mode has one user, so it has no
sharing. Alerts are never shared.

## Sharing

Open the layout menu by the symbol and choose **Share…**, or choose **Share**
beside a watchlist under **Watchlists → Manage**. Type a username, pick what
they may do, and choose **Share**:

| They may | Read only | Edit |
|---|---|---|
| See it, and a layout's drawings | Yes | Yes |
| Change it: a layout's charts and drawings, a watchlist's rows | No | Yes |
| Rename a layout | No | Yes |
| Make it their default, delete it, or share it | No | No |
| Save a copy with **Save as…** | Yes, without the drawings | Yes, without the drawings |

The same dialog lists who it is shared with. Change what someone may do, or
choose **Remove** to stop sharing with them. Either takes effect at once: a
user who has the layout open sees the change, and one whose access was removed
is told the layout is no longer shared with them.

## Shared with you

Layouts shared with you are listed under **Shared with me** in the layout menu,
with their owner. Watchlists shared with you are listed at the bottom of the
watchlist picker and under **Watchlists → Manage**.

Edits to a layout shared to edit are saved the same way as to your own, so if
the owner and you change it at the same time, the later change is applied on
top of the earlier one, as between two tabs. A layout shared read only shows
**Shared with you, read only**, and nothing you change on it is saved; save a
copy to keep your changes.

An alert drawn on a layout that is not yours is refused: alerts follow only
their owner's own layouts and drawings.

## What is recorded

Each share, change of access, and removal is written to the audit log
(FR-USER-07) with the user it concerns and what they may do.
