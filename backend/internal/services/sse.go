package services

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"weddingdb/internal/utils"
)

// GuestEvent represents a guest mutation event for SSE broadcasting.
type GuestEvent struct {
	Type      string          `json:"type"` // "create", "update", "delete", "checkin", "checkout", "seat_assign"
	GuestID   string          `json:"guestId"`
	WeddingID string          `json:"weddingId"`
	Guest     *GuestEventData `json:"guest,omitempty"`
	Timestamp int64           `json:"timestamp"`
	// Origin is the publishing replica's hub id. A replica skips its own Redis
	// echo because it already delivered the event to its local clients.
	Origin string `json:"origin,omitempty"`
}

// GuestEventData is the guest payload in an SSE event.
type GuestEventData struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Email       string   `json:"email"`
	Pax         int      `json:"pax"`
	RSVP        string   `json:"rsvp"`
	IsVip       bool     `json:"isVip"`
	Notes       string   `json:"notes"`
	Dietary     []string `json:"dietary"`
	TableID     *string  `json:"tableId"`
	SeatNum     *int     `json:"seatNum"`
	CheckedInAt *string  `json:"checkedInAt"`
	AngbaoAmt   *int     `json:"angbaoAmt"`
	GiftItem    *string  `json:"giftItem"`
	Pinyin      string   `json:"pinyin"`
	// UpdatedAt is the row's write time, so a client can drop an event that
	// arrives after a newer one (out-of-order delivery, reconnect replay).
	UpdatedAt string `json:"updatedAt"`
}

// SSEClient represents a connected SSE client.
type SSEClient struct {
	ID          string
	WeddingID   uuid.UUID
	UserID      uuid.UUID
	Chan        chan []byte
	Done        chan struct{}
	doneOnce    sync.Once
	releaseOnce sync.Once
	mu          sync.RWMutex
	deadline    time.Time
}

const sseLeaseDuration = 30 * time.Second

// sseResyncType is a control event, not a guest mutation: every replica closes
// its local streams for the wedding so clients reconnect and refetch a snapshot
// that includes an event this deployment could not deliver.
const sseResyncType = "resync"

// sseTablesType is a control event, not a guest mutation: the wedding's tables
// or layout changed, so clients refetch both. It carries no guest payload.
const sseTablesType = "tables"

// KEYS[1] holds the wedding's leases (cap 100), KEYS[2] the user's (cap 20).
// Returns 1 on success, 0 when the wedding is full, -1 when the user is.
var sseAcquire = redis.NewScript(`
local now = redis.call('TIME')
local ms = now[1] * 1000 + math.floor(now[2] / 1000)
for _, k in ipairs(KEYS) do redis.call('ZREMRANGEBYSCORE', k, '-inf', ms) end
if redis.call('ZCARD', KEYS[1]) >= 100 then return 0 end
if redis.call('ZCARD', KEYS[2]) >= 20 then return -1 end
for _, k in ipairs(KEYS) do
  redis.call('ZADD', k, ms + ARGV[2], ARGV[1])
  redis.call('PEXPIRE', k, ARGV[2])
end
return 1`)

var sseRenew = redis.NewScript(`
local now = redis.call('TIME')
local ms = now[1] * 1000 + math.floor(now[2] / 1000)
for _, k in ipairs(KEYS) do
  local expiry = redis.call('ZSCORE', k, ARGV[1])
  if not expiry or tonumber(expiry) <= ms then return 0 end
end
for _, k in ipairs(KEYS) do
  redis.call('ZADD', k, ms + ARGV[2], ARGV[1])
  redis.call('PEXPIRE', k, ARGV[2])
end
return 1`)

func (c *SSEClient) Deadline() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.deadline
}

func (c *SSEClient) key() string { return "wedding:" + c.WeddingID.String() + ":sse-leases" }

func (c *SSEClient) userKey() string { return "user:" + c.UserID.String() + ":sse-leases" }

func (c *SSEClient) keys() []string { return []string{c.key(), c.userKey()} }

// SSEHub manages SSE connections per wedding and Redis pub/sub.
type SSEHub struct {
	mu      sync.RWMutex
	clients map[uuid.UUID]map[string]*SSEClient // weddingID -> clientID -> client
	redis   *redis.Client
	pubsub  *redis.PubSub
	ctx     context.Context
	cancel  context.CancelFunc
	// publish serializes outgoing events through one goroutine, so a check-in
	// and its undo keep the order they were written in instead of the order two
	// goroutines happened to run.
	publish chan publishRequest
	// ponytail: closed after PSubscribe ACKs so the first Publish is not lost during Redis warm-up.
	// Race B (client joins SSE mid-publish) is not addressed here — fix needs a per-wedding replay buffer.
	ready chan struct{}
	// stopped closes when publishLoop has drained the queue and exited.
	stopped chan struct{}
	// resyncInFlight collapses resync broadcasts during a Redis outage: one
	// marker per wedding at a time, so a broken Redis cannot turn every failed
	// event into another blocking publish.
	resyncInFlight sync.Map
	// id marks this replica's own events so its subscriber can skip the echo.
	id string
}

// ssePublishQueue bounds the ordered publish queue. A full queue drops the
// event and forces local clients to reconnect, so a slow Redis cannot block
// guest writes.
const ssePublishQueue = 1024

// sseReadyTimeout bounds how long bootstrap and subscribeRedis wait for Redis
// to confirm the hub's PSubscribe before giving up on it.
const sseReadyTimeout = 5 * time.Second

type publishRequest struct {
	weddingID uuid.UUID
	event     GuestEvent
}

// NewSSEHub creates a new SSEHub and starts the Redis subscriber.
func NewSSEHub(rdb *redis.Client) *SSEHub {
	ctx, cancel := context.WithCancel(context.Background())
	hub := &SSEHub{clients: make(map[uuid.UUID]map[string]*SSEClient), redis: rdb, ctx: ctx, cancel: cancel, publish: make(chan publishRequest, ssePublishQueue), ready: make(chan struct{}), stopped: make(chan struct{}), id: uuid.NewString()}
	// Created here, not in the goroutine, so Shutdown reads it without a race.
	// With no pattern yet it makes no network call; subscribeRedis subscribes.
	hub.pubsub = rdb.PSubscribe(ctx)
	go hub.subscribeRedis()
	go hub.publishLoop()
	select {
	case <-hub.ready:
	case <-time.After(sseReadyTimeout):
		log.Printf("SSE: PSubscribe not ready after 5s; Publish will error until Redis recovers")
	}
	return hub
}

// waitSubscription blocks until the first *redis.Subscription arrives on ch,
// ctx ends, the channel closes, or sseReadyTimeout passes. The hub is not ready
// yet, so no client stream exists to receive anything before it.
func (h *SSEHub) waitSubscription(ch <-chan interface{}) {
	timer := time.NewTimer(sseReadyTimeout)
	defer timer.Stop()
	for {
		select {
		case <-h.ctx.Done():
			return
		case <-timer.C:
			return
		case v, ok := <-ch:
			if !ok {
				return
			}
			if _, ok := v.(*redis.Subscription); ok {
				return
			}
		}
	}
}

// subscribeRedis listens on the wildcard Redis channel and fans out to local clients.
func (h *SSEHub) subscribeRedis() {
	subErr := h.pubsub.PSubscribe(h.ctx, "wedding:*:guests")
	if subErr != nil {
		log.Printf("SSE: PSubscribe failed: %v", subErr)
	}
	// PSubscribe and Ping only write to the subscriber connection; neither waits
	// for a reply, so a nil error does not mean Redis confirmed the subscription.
	pingErr := h.pubsub.Ping(h.ctx)
	if pingErr != nil {
		log.Printf("SSE: PSubscribe ping failed: %v", pingErr)
	}
	// Subscriptions as well as messages: go-redis re-subscribes on its own after
	// a dropped connection, and Channel() would hide that. Events published while
	// the subscriber was down are lost, so a re-subscribe must close local
	// streams and let each client reconnect and refetch a snapshot.
	ch := h.pubsub.ChannelWithSubscriptions()
	// Clients can join as soon as ready closes, so only report ready once Redis
	// confirmed this hub's own PSubscribe (the first *redis.Subscription); events
	// lost before then have no client to stale. If a write failed, Redis is
	// unreachable or the confirmation was lost: close ready now, and the first
	// Subscription arriving below closes streams because clients may have joined.
	if subErr == nil && pingErr == nil {
		h.waitSubscription(ch)
	}
	close(h.ready)
	for {
		select {
		case <-h.ctx.Done():
			return
		case v, ok := <-ch:
			if !ok {
				return
			}
			switch v := v.(type) {
			case *redis.Subscription:
				// The boot confirmation was consumed above when the writes won.
				// Any Subscription here means go-redis re-subscribed after a gap,
				// so events published meanwhile are lost: close local streams and
				// let each client reconnect and refetch a snapshot.
				h.CloseStreams()
			case *redis.Message:
				wid := extractWeddingID(v.Channel)
				if wid == uuid.Nil {
					continue
				}
				var meta struct{ Type, Origin string }
				if err := json.Unmarshal([]byte(v.Payload), &meta); err == nil {
					// This replica delivered that event to its clients directly already.
					// An empty origin means the publisher sent no replica id (a bare or
					// hand-built hub), so it is not provably our echo.
					if h.id != "" && meta.Origin == h.id {
						continue
					}
					if meta.Type == sseResyncType {
						h.reconnectWedding(wid)
						continue
					}
				}
				h.fanoutLocal(wid, []byte(v.Payload))
			}
		}
	}
}

// fanoutLocal delivers one payload to this replica's clients for a wedding. A
// resync payload closes the streams instead, so clients refetch a snapshot.
func (h *SSEHub) fanoutLocal(weddingID uuid.UUID, payload []byte) {
	var meta struct{ Type string }
	if json.Unmarshal(payload, &meta) == nil && meta.Type == sseResyncType {
		h.reconnectWedding(weddingID)
		return
	}
	h.mu.RLock()
	clients := make([]*SSEClient, 0, len(h.clients[weddingID]))
	for _, client := range h.clients[weddingID] {
		clients = append(clients, client)
	}
	h.mu.RUnlock()
	for _, client := range clients {
		select {
		case client.Chan <- payload:
		default:
			// A dropped event leaves the snapshot stale; force reconnect/resync instead.
			client.doneOnce.Do(func() { close(client.Done) })
		}
	}
}

// Subscribe atomically acquires deployment-wide wedding and user leases before
// registering a client.
func (h *SSEHub) Subscribe(ctx context.Context, weddingID, userID uuid.UUID) (*SSEClient, error) {
	client := &SSEClient{ID: uuid.New().String(), WeddingID: weddingID, UserID: userID, Chan: make(chan []byte, 64), Done: make(chan struct{})}
	start := time.Now()
	result, err := sseAcquire.Run(ctx, h.redis, client.keys(), client.ID, sseLeaseDuration.Milliseconds()).Int()
	if err != nil {
		return nil, fmt.Errorf("acquire SSE lease: %w", err)
	}
	switch result {
	case 0:
		return nil, ErrSSECapacity
	case -1:
		return nil, ErrSSEUserCapacity
	}
	client.deadline = start.Add(sseLeaseDuration)
	if !time.Now().Before(client.deadline) {
		h.Unsubscribe(client) // release the leases the script just took
		return nil, fmt.Errorf("SSE lease expired during acquisition")
	}
	h.mu.Lock()
	if h.clients[weddingID] == nil {
		h.clients[weddingID] = make(map[string]*SSEClient)
	}
	h.clients[weddingID][client.ID] = client
	h.mu.Unlock()
	log.Printf("SSE: client %s connected for wedding %s", client.ID, weddingID)
	go h.renewLease(client)
	return client, nil
}

func (h *SSEHub) renewLease(client *SSEClient) {
	ticker := time.NewTicker(sseLeaseDuration / 3)
	defer ticker.Stop()
	for {
		select {
		case <-client.Done:
			return
		case <-h.ctx.Done():
			client.doneOnce.Do(func() { close(client.Done) })
			return
		case <-ticker.C:
			start := time.Now()
			ctx, cancel := context.WithDeadline(h.ctx, client.Deadline())
			result, err := sseRenew.Run(ctx, h.redis, client.keys(), client.ID, sseLeaseDuration.Milliseconds()).Int()
			cancel()
			if err != nil || result == 0 || !time.Now().Before(client.Deadline()) {
				client.doneOnce.Do(func() { close(client.Done) })
				return
			}
			client.mu.Lock()
			client.deadline = start.Add(sseLeaseDuration)
			client.mu.Unlock()
		}
	}
}

// Unsubscribe removes an SSE client.
func (h *SSEHub) Unsubscribe(client *SSEClient) {
	h.mu.Lock()
	if clients, ok := h.clients[client.WeddingID]; ok {
		delete(clients, client.ID)
		if len(clients) == 0 {
			delete(h.clients, client.WeddingID)
		}
	}
	h.mu.Unlock()
	client.doneOnce.Do(func() { close(client.Done) })
	client.releaseOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		for _, key := range client.keys() {
			if err := h.redis.ZRem(ctx, key, client.ID).Err(); err != nil {
				log.Printf("SSE: lease release failed: %v", err)
			}
		}
	})
	log.Printf("SSE: client %s disconnected from wedding %s", client.ID, client.WeddingID)
}

// publishLoop drains the publish queue in order. On shutdown it publishes
// what is still queued, so writes committed during the HTTP drain still reach
// other replicas.
func (h *SSEHub) publishLoop() {
	defer close(h.stopped)
	for {
		select {
		case <-h.ctx.Done():
			for {
				select {
				case req := <-h.publish:
					h.publishQueued(req)
				default:
					return
				}
			}
		case req := <-h.publish:
			h.publishQueued(req)
		}
	}
}

func (h *SSEHub) publishQueued(req publishRequest) {
	if err := h.Publish(context.Background(), req.weddingID, req.event); err != nil {
		log.Printf("SSE: publish %s for guest %s in wedding %s: %v", req.event.Type, req.event.GuestID, req.weddingID, err)
		// This replica could not publish, so no replica's clients can
		// trust their snapshot. Reconnect local clients and ask every
		// replica to do the same through Redis.
		h.reconnectWedding(req.weddingID)
		h.broadcastResync(context.Background(), req.weddingID)
	}
}

// publishTablesChanged tells every connected client that this wedding's tables
// or layout changed. Same ordered queue and full-queue behaviour as publishGuest.
// A nil hub publishes nothing.
func (h *SSEHub) publishTablesChanged(weddingID uuid.UUID) {
	if h == nil {
		return
	}

	event := GuestEvent{
		Type:      sseTablesType,
		WeddingID: utils.EncodeUUID(weddingID),
		Timestamp: time.Now().UnixMilli(),
	}

	select {
	case h.publish <- publishRequest{weddingID: weddingID, event: event}:
	case <-h.ctx.Done():
	default:
		// Queue is full: never block the committed write. Drop the event and
		// force a reconnect/resync so clients do not keep a stale table list.
		slog.Error("SSE: publish queue full; dropping tables event and forcing client resync",
			"wedding", weddingID)
		h.reconnectWedding(weddingID)
		go h.broadcastResync(context.Background(), weddingID)
	}
}

// Publish sends a guest event to Redis for cross-instance broadcasting.
func (h *SSEHub) Publish(ctx context.Context, weddingID uuid.UUID, event GuestEvent) error {
	select {
	case <-h.ready:
	default:
		return fmt.Errorf("SSE hub not ready")
	}
	event.Origin = h.id
	data, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("marshal guest event: %w", err)
	}
	receivers, err := h.redis.Publish(ctx, fmt.Sprintf("wedding:%s:guests", weddingID.String()), data).Result()
	if err != nil {
		return err
	}
	// Deliver locally ourselves: a down or reconnecting subscriber here would
	// otherwise drop this event for this replica's clients until they resync.
	// The subscriber skips the echo of this publish by its origin marker.
	h.fanoutLocal(weddingID, data)
	if receivers == 0 {
		log.Printf("SSE: no subscriber received event %s for wedding %s; local clients were delivered directly", event.Type, weddingID)
	}
	return nil
}

// CloseStreams ends every local SSE stream so the HTTP server can drain. The
// hub keeps publishing; call Shutdown after the server has stopped.
func (h *SSEHub) CloseStreams() {
	h.mu.RLock()
	weddings := slices.Collect(maps.Keys(h.clients))
	h.mu.RUnlock()
	for _, wid := range weddings {
		h.reconnectWedding(wid)
	}
}

// Shutdown publishes the events still queued, bounded by ctx, then stops the
// Redis subscriber.
func (h *SSEHub) Shutdown(ctx context.Context) {
	h.cancel()
	select {
	case <-h.stopped:
	case <-ctx.Done():
		log.Printf("SSE: shutdown before the publish queue drained: %v", ctx.Err())
	}
	if h.pubsub != nil {
		if err := h.pubsub.Close(); err != nil {
			log.Printf("SSE: subscriber close failed: %v", err)
		}
	}
}

func extractWeddingID(channel string) uuid.UUID {
	parts := strings.Split(channel, ":")
	if len(parts) != 3 {
		return uuid.Nil
	}
	wid, err := uuid.Parse(parts[1])
	if err != nil {
		return uuid.Nil
	}
	return wid
}
