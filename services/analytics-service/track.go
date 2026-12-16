package main

// Visitor tracking: a public ingest endpoint for page views and clicks sent by
// the browser, stored in two collections you can query directly in MongoDB:
//
//	visitevents   one document per event (page_view, click, page_leave, custom)
//	visitsessions one document per browser session, rolled up from its events
//
// Nothing typed into a form is ever recorded - only what was clicked and where.

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const (
	maxTrackBody   = 64 << 10 // 64 KiB per batch
	maxBatchEvents = 50
	eventRetention = 90 * 24 * time.Hour
)

var allowedEventTypes = map[string]bool{
	"page_view":  true,
	"click":      true,
	"page_leave": true,
	"custom":     true,
}

type trackEvent struct {
	Type       string `json:"type"`
	Path       string `json:"path"`
	TS         int64  `json:"ts"` // client clock, ms since epoch
	Label      string `json:"label"`
	Tag        string `json:"tag"`
	Href       string `json:"href"`
	TrackID    string `json:"trackId"`
	DurationMs int64  `json:"durationMs"`
}

type trackBatch struct {
	VisitorID string       `json:"visitorId"`
	SessionID string       `json:"sessionId"`
	Referrer  string       `json:"referrer"`
	Screen    string       `json:"screen"`
	Language  string       `json:"language"`
	Events    []trackEvent `json:"events"`
}

// Tracker owns the visit collections.
type Tracker struct {
	events   *mongo.Collection
	sessions *mongo.Collection
}

func NewTracker(db *mongo.Database) *Tracker {
	return &Tracker{events: db.Collection("visitevents"), sessions: db.Collection("visitsessions")}
}

func (t *Tracker) EnsureIndexes(ctx context.Context) error {
	_, err := t.events.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "sessionId", Value: 1}, {Key: "ts", Value: 1}}},
		{Keys: bson.D{{Key: "ts", Value: -1}}},
		// Old events age out on their own so the free-tier DB doesn't fill up.
		{Keys: bson.D{{Key: "createdAt", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(int32(eventRetention / time.Second))},
	})
	if err != nil {
		return err
	}
	_, err = t.sessions.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "sessionId", Value: 1}}, Options: options.Index().SetUnique(true)},
		{Keys: bson.D{{Key: "lastSeen", Value: -1}}},
		{Keys: bson.D{{Key: "visitorId", Value: 1}}},
	})
	return err
}

// clip trims to at most n runes (so multi-byte characters are never split).
func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

func looksLikeBot(ua string) bool {
	ua = strings.ToLower(ua)
	for _, k := range []string{"bot", "crawl", "spider", "headless", "lighthouse", "preview", "monitor", "curl", "python-requests"} {
		if strings.Contains(ua, k) {
			return true
		}
	}
	return ua == ""
}

func clientIP(r *http.Request) string {
	if v := r.Header.Get("x-client-ip"); v != "" {
		return clip(v, 64)
	}
	if v := r.Header.Get("x-forwarded-for"); v != "" {
		return clip(strings.TrimSpace(strings.Split(v, ",")[0]), 64)
	}
	return ""
}

func (a *App) handleTrack(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxTrackBody)
	var b trackBatch
	if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	b.VisitorID, b.SessionID = clip(b.VisitorID, 64), clip(b.SessionID, 64)
	if b.VisitorID == "" || b.SessionID == "" || len(b.Events) == 0 {
		writeErr(w, http.StatusBadRequest, "visitorId, sessionId and events are required")
		return
	}
	if len(b.Events) > maxBatchEvents {
		b.Events = b.Events[:maxBatchEvents]
	}

	ua := clip(r.Header.Get("User-Agent"), 300)
	ip := clientIP(r)
	userID := clip(r.Header.Get("x-user-id"), 64) // set by the gateway only when the cookie is valid
	userEmail := clip(r.Header.Get("x-user-email"), 120)
	isBot := looksLikeBot(ua)
	now := time.Now()

	docs := make([]any, 0, len(b.Events))
	var pageViews, clicks int64
	var first, last time.Time
	var lastPath string
	for _, e := range b.Events {
		if !allowedEventTypes[e.Type] {
			continue
		}
		ts := now
		// Trust the client clock only within a sane window (queued events can be
		// a few minutes old; anything far off is a wrong clock or tampering).
		if e.TS > 0 {
			if c := time.UnixMilli(e.TS); c.After(now.Add(-24*time.Hour)) && c.Before(now.Add(time.Minute)) {
				ts = c
			}
		}
		switch e.Type {
		case "page_view":
			pageViews++
		case "click":
			clicks++
		}
		if first.IsZero() || ts.Before(first) {
			first = ts
		}
		if ts.After(last) {
			last, lastPath = ts, clip(e.Path, 300)
		}
		docs = append(docs, bson.M{
			"visitorId":  b.VisitorID,
			"sessionId":  b.SessionID,
			"userId":     userID,
			"type":       e.Type,
			"path":       clip(e.Path, 300),
			"label":      clip(e.Label, 120),
			"tag":        clip(e.Tag, 20),
			"href":       clip(e.Href, 300),
			"trackId":    clip(e.TrackID, 80),
			"durationMs": e.DurationMs,
			"ts":         ts,
			"createdAt":  now,
			"isBot":      isBot,
		})
	}
	if len(docs) == 0 {
		writeErr(w, http.StatusBadRequest, "no valid events")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	if _, err := a.tracker.events.InsertMany(ctx, docs); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not store events")
		return
	}

	set := bson.M{"lastSeen": last, "lastPath": lastPath}
	if userID != "" {
		set["userId"], set["userEmail"] = userID, userEmail
	}
	_, err := a.tracker.sessions.UpdateOne(ctx,
		bson.M{"sessionId": b.SessionID},
		bson.M{
			"$set": set,
			"$min": bson.M{"firstSeen": first},
			"$inc": bson.M{"pageViews": pageViews, "clicks": clicks, "events": int64(len(docs))},
			"$setOnInsert": bson.M{
				"visitorId": b.VisitorID,
				"ip":        ip,
				"userAgent": ua,
				"referrer":  clip(b.Referrer, 300),
				"screen":    clip(b.Screen, 20),
				"language":  clip(b.Language, 20),
				"isBot":     isBot,
				"createdAt": now,
			},
		},
		options.UpdateOne().SetUpsert(true))
	if err != nil {
		// Events are already saved; a failed roll-up shouldn't fail the request.
		writeJSON(w, http.StatusAccepted, map[string]any{"success": true, "stored": len(docs), "sessionRollup": false})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"success": true, "stored": len(docs)})
}
