# Analytics Service (Go)

Consumes entry/org events from Redis Streams, keeps per-org metrics in MongoDB,
and serves them to the dashboard — including a live Server-Sent Events feed.

## Endpoints (behind the gateway at `/api/analytics/...`)
| Method | Path | Notes |
|---|---|---|
| GET | `/analytics/org/{orgId}?projectId=` | Org metrics |
| GET | `/analytics/user/{userId}?orgId=&projectId=` | One user's activity |
| GET | `/analytics/overview?orgId=&projectId=` | Org + caller's activity |
| GET | `/analytics/stream?orgId=&projectId=` | SSE: pushes `metrics` on every change |
| GET | `/health`, `/api/health` | Health checks |

All analytics routes require `x-user-id` (set by the gateway) and check org
membership with org-service (cached 5 min).

## How it works
- One goroutine per Redis stream (`entry:created|updated|deleted`, `org:member.joined`),
  using the same consumer groups as the old Node service. Unacked messages are
  re-processed on startup.
- Every write is an atomic MongoDB `$inc`/upsert, so concurrent events can't lose counts.
- After each event, an in-process hub signals every open SSE stream for that org.

## Run
```bash
go test ./...
go run .            # reads env vars from .env.example
docker compose up -d --build analytics-service   # from repo root
```

## Visitor tracking

The browser (`client/utils/tracker.js`) posts batched page views, clicks and
time-on-page to `POST /api/track` (public; gateway -> `POST /track` here).
Data lands in the analytics database (`tt-analytics`):

- `visitsessions` - one doc per browser session: `firstSeen`, `lastSeen`, `pageViews`, `clicks`, `ip`, `userAgent`, `referrer`, `userId`/`userEmail` (if logged in), `isBot`
- `visitevents` - one doc per event: `type` (`page_view` | `click` | `page_leave` | `custom`), `path`, `label`, `tag`, `href`, `trackId`, `durationMs`, `ts`

Events expire after 90 days (TTL index). Typed input is never recorded.
Add `data-track="name"` to any element to give its clicks a stable id.

```js
// mongosh, use tt-analytics
db.visitsessions.find({ isBot: false }).sort({ lastSeen: -1 }).limit(20)   // who visited
db.visitevents.find({ sessionId: "<id>" }).sort({ ts: 1 })                  // what one visitor did
db.visitevents.aggregate([{ $match: { type: "click" } },
  { $group: { _id: { path: "$path", label: "$label" }, n: { $sum: 1 } } }, { $sort: { n: -1 } }])  // top clicks
db.visitsessions.countDocuments({ isBot: false, firstSeen: { $gte: new Date(Date.now() - 864e5) } }) // visitors, last 24h
```
