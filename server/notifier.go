package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/notify"
)

// Global setting key (stored in the settings key-value table, no need to create a table).
const (
	// settingNotifyEnabled is the master push switch. Default on: used for one-click emergency stop during maintenance,
	// rather than the condition for enabling the feature—the real enabling condition is "whether a channel is configured".
	settingNotifyEnabled = "notify_enabled"
	// settingNotifyPublicBaseURL is the external access URL used to generate vulnerability detail backlinks
	// (e.g. https://artex.example.com). If left empty, messages will not include a backlink button.
	// There is no reusable external address configuration in the project, so one is added here.
	settingNotifyPublicBaseURL = "notify_public_base_url"
	// settingNotifyDigestMinutes is the digest mode interval (minutes).
	settingNotifyDigestMinutes = "notify_digest_interval_min"
)

const (
	// notifyTick is the polling interval of the delivery engine. 3 seconds is the upper limit for the engine's real-time responsiveness,
	// Also the main source of latency between "vulnerability persisted" and "message reaches IM".
	notifyTick = 3 * time.Second
	// notifyLease is the lease duration when claiming a delivery. It must be significantly greater than the worst-case duration of a single delivery
	// (the notify package's HTTP client timeout is 15 seconds), otherwise the same row could be picked up by two
	// dispatcher delivers concurrently.
	notifyLease = 3 * time.Minute
	// notifyFanOutPerTick limits the number of events dispatched per tick, to avoid when a channel is first enabled
	// Expand all historical backlog into delivery tasks in one go.
	notifyFanOutPerTick = 200
	// notifyDefaultDigestMinutes is the default value for the digest period.
	notifyDefaultDigestMinutes = 30
	// notifyUnlimitedBurstPerTick is the per-tick delivery limit when the channel has no rate limit set.
	// Its purpose is to prevent "one channel configured as unlimited + one scan finding thousands of vulnerabilities" from
	// Single-round loop stretched into a long blocking wait.
	notifyUnlimitedBurstPerTick = 50
	// notifyMaxSendsPerChannelPerTick is the maximum number of deliveries per channel per tick.
	//
	// This upper limit is derived backward from the **lease duration**: when claiming, the row is stamped with a lease (notifyLease = 3 minutes),
	// If the number of serial deliveries in one round is so large that the worst-case duration exceeds the lease, the lease expires before the last few are sent.
	// Within a single process it doesn't matter (Run runs serially in a single goroutine; tick won't re-enter), but **two
	// when processes connect to the same database**, the peer will reclaim rows with expired leases and resend them, and will also
	// attempts incremented twice, and marked as failed while the original process is still delivering.
	//
	// Value: 3-minute lease / 30-second per-attempt timeout = 6 is **exactly using up the lease**, zero margin,
	// cannot be taken; choosing 5 leaves a 30-second margin for a worst-case duration of 150 seconds. This relationship is
	// TestNotifyTickBudgetFitsWithinLease pins this down — changing notifyLease,
	// Either notifySendTimeout or this value will make that assertion fail.
	notifyMaxSendsPerChannelPerTick = 5
	// notifySendTimeout is the timeout for a single delivery. It also determines the value of the previous constant,
	// Their product must not exceed notifyLease; see TestNotifyTickBudgetFitsWithinLease.
	notifySendTimeout = 30 * time.Second
)

// notifyBackoff is the backoff sequence for retries on failure, indexed by the number of attempts already made.
// 3 attempts (including the first) correspond to db.MaxNotifyAttempts; both must be changed together.
var notifyBackoff = []time.Duration{
	time.Second,
	5 * time.Second,
	30 * time.Second,
}

// Notifier is the delivery engine for vulnerability push notifications.
//
// Runs alongside the Scheduler as an independent goroutine (see server.New). Deliberately does not reuse
// Scheduler tick: the real-time push requirement (3 seconds) differs from the trigger's business cadence,
// And failures of the two are independent—a stuck push should not affect agent triggering.
type Notifier struct {
	s  *Server
	pg *db.DB

	// mu protects buckets. With few channels and low contention, one mutex is enough,
	// Not worth introducing a finer-grained structure for it.
	mu      sync.Mutex
	buckets map[int64]*notifyBucket
}

// notifyBucket is a token bucket for a single channel.
//
// Using a token bucket instead of a sliding window that "counts per minute then resets" is because the latter has terrible boundary effects:
// sending a full 20 messages at the end of a window and another 20 the next instant means 40 in one second to the platform,
// Will be rate-limited; the token bucket refills at a constant rate, naturally avoiding such bursts.
type notifyBucket struct {
	tokens   float64
	lastFill time.Time
}

func newNotifier(s *Server) *Notifier {
	return &Notifier{s: s, pg: s.m.pg, buckets: map[int64]*notifyBucket{}}
}

// Run loops until ctx is done. Started once by server.New.
func (n *Notifier) Run(ctx context.Context) {
	if n.pg == nil {
		return
	}
	t := time.NewTicker(notifyTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n.step(ctx)
		}
	}
}

// step runs one round: first dispatch new events, then deliver due tasks.
//
// Any step failure only logs and does not interrupt the loop—notification system failures must never escalate to process-level issues.
// Each tick is independent; the next round will retry naturally.
func (n *Notifier) step(ctx context.Context) {
	if !n.enabled() {
		return
	}
	if _, _, err := n.pg.FanOutPendingEvents(ctx, notifyFanOutPerTick); err != nil {
		log.Printf("[notify] failed to dispatch event: %v", err)
		return
	}
	channels, err := n.pg.ListNotificationChannels(ctx)
	if err != nil {
		log.Printf("[notify] failed to read channel: %v", err)
		return
	}
	baseURL := n.publicBaseURL()
	for _, ch := range channels {
		if !ch.IsEnabled() {
			continue
		}
		// The token bucket's unit of measurement is **number of messages** (equivalent to HTTP requests), not number of vulnerabilities.
		// In real-time mode both are the same (one vulnerability, one message); in summary mode an entire batch of vulnerabilities is combined into
		// One message, so it consumes only one token.
		//
		// Both modes first check the token bucket, then acquire according to quota — the order must not be reversed, otherwise those blocked by rate limiting
		// Delivery has already exhausted its retry count.
		now := time.Now()
		if ch.Mode == db.NotifyModeDigest {
			tokens, claimLimit := digestTickPlan()
			if n.takeTokens(ch.ID, ch.RatePerMin, tokens, now) <= 0 {
				continue
			}
			n.stepDigest(ctx, ch, claimLimit, baseURL)
			continue
		}
		allow := n.takeTokens(ch.ID, ch.RatePerMin, notifyMaxSendsPerChannelPerTick, now)
		if allow <= 0 {
			continue
		}
		n.stepRealtime(ctx, ch, allow, baseURL)
	}
}

// digestTickPlan returns the token consumption and batch size upper bound for the digest channel in this round.
//
// The two return values are **two different dimensions**, which is exactly why this is a separate function:
//
//   - tokens is the message count. A batch of vulnerabilities is merged into one message and sent in one HTTP request, so it is always 1.
//     rate_per_min therefore still applies to digest (at most this many summary messages per minute).
//   - claimLimit is the maximum number of vulnerabilities this batch can hold. It is constrained only by the memory upper bound, unrelated to the request budget.
//
// Previously, to make rate_per_min apply to digest, the per-round request budget was
// (notifyMaxSendsPerChannelPerTick, back-calculated from the lease) is passed down directly as the batch size.
// The consequence is that a channel with rate_per_min=20 only refills 1 token in a 3-second tick, so each summary
// A message contains only 1 vulnerability—digest degrades into a "real-time push with summary text", and readers receive a series of
// "1 new vulnerability in the last 30 minutes", while db.MaxDigestBatchSize is never reachable.
//
// This symptom is hard to spot in end-to-end tests (existing cases all manually pass a sufficiently large limit to
// stepDigest, bypassing the quota calculation in step), so the decision is centralized here by
// TestDigestTickPlanDecouplesBatchSizeFromSendBudget pins this directly.
func digestTickPlan() (tokens, claimLimit int) {
	return 1, db.MaxDigestBatchSize
}

// stepRealtime claims and delivers real-time tasks for a channel, one vulnerability per message.
func (n *Notifier) stepRealtime(ctx context.Context, ch *db.NotificationChannel, allow int, baseURL string) {
	deliveries, err := n.pg.ClaimRealtimeDeliveries(ctx, ch.ID, allow, notifyLease)
	if err != nil {
		log.Printf("[notify] failed to claim real-time delivery channel=%d: %v", ch.ID, err)
		return
	}
	if len(deliveries) == 0 {
		return
	}
	channel, cfg, ok := n.adapt(ch)
	if !ok {
		_ = n.pg.FailDeliveries(ctx, deliveryIDs(deliveries), fmt.Sprintf("Channel type %q is not registered", ch.Kind))
		return
	}
	for _, dl := range deliveries {
		msg, err := n.renderSingle(ctx, dl, baseURL)
		if err != nil {
			// Render failure is a local data issue; retrying won't help.
			_ = n.pg.FailDeliveries(ctx, []int64{dl.ID}, err.Error())
			continue
		}
		n.send(ctx, channel, cfg, msg, []*db.NotificationDelivery{dl})
	}
}

// stepDigest aggregates pending deliveries for a channel into one message and sends it when the batch expires.
func (n *Notifier) stepDigest(ctx context.Context, ch *db.NotificationChannel, allow int, baseURL string) {
	window := n.digestInterval()
	due, err := n.pg.DigestBatchDue(ctx, ch.ID, window)
	if err != nil {
		log.Printf("[notify] failed to determine summary batch channel=%d: %v", ch.ID, err)
		return
	}
	if !due {
		return
	}
	deliveries, err := n.pg.ClaimDigestBatch(ctx, ch.ID, allow, notifyLease)
	if err != nil {
		log.Printf("[notify] failed to claim summary batch channel=%d: %v", ch.ID, err)
		return
	}
	if len(deliveries) == 0 {
		return
	}
	channel, cfg, ok := n.adapt(ch)
	if !ok {
		_ = n.pg.FailDeliveries(ctx, deliveryIDs(deliveries), fmt.Sprintf("Channel type %q is not registered", ch.Kind))
		return
	}
	msg, included, err := n.renderBatch(ctx, deliveries, baseURL, int(window.Minutes()))
	if err != nil {
		_ = n.pg.FailDeliveries(ctx, deliveryIDs(deliveries), err.Error())
		return
	}
	// Deliveries with a corrupted snapshot that failed to enter the message must be explicitly marked as failed. Otherwise they will remain in
	// outside included, neither in the message nor in the failure list—on successful send, their status will be
	// Subsequent batch marking is missed, so it stays in sending forever until the lease expires and it gets repeatedly claimed.
	if skipped := excludeDeliveries(deliveries, included); len(skipped) > 0 {
		reason := "Event snapshot cannot be parsed; this vulnerability cannot be rendered as a message"
		if fErr := n.pg.FailDeliveries(ctx, deliveryIDs(skipped), reason); fErr != nil {
			log.Printf("[notify] mark bad snapshot delivery failed channel=%s ids=%v: %v", ch.Kind, deliveryIDs(skipped), fErr)
		}
		log.Printf("[notify] skipping %d deliveries with unparseable snapshots channel=%d", len(skipped), ch.ID)
	}
	// Only hand those that made it into the message to send: included[i] corresponds strictly to msg.Items[i],
	// send relies on this correspondence to map “the channel report contained the first K items” onto the correct delivery row.
	n.send(ctx, channel, cfg, msg, included)
}

// send delivers and transitions state based on the result.
//
// Deliveries in the same batch (possibly dozens in summary mode) share one send result: either delivered, or the whole batch is retried.
// No per-item retry—a summary message is one message; resending part of it would corrupt batch semantics.
//
// The only exception is **segmentation caused by the channel length limit**: the channel report actually contained only the first K items,
// Then from the K+1th item onward, it must be left for the next batch instead of being marked successful along with the rest. Otherwise, the truncated
// Those vulnerabilities are neither in the message nor in the failure list; they have completely disappeared.
func (n *Notifier) send(ctx context.Context, channel notify.Channel, cfg map[string]any, msg notify.Message, deliveries []*db.NotificationDelivery) {
	// Set a per-delivery cap so one stuck channel doesn't hold up all remaining channels in this round.
	sendCtx, cancel := context.WithTimeout(ctx, notifySendTimeout)
	defer cancel()
	delivered, err := channel.Send(sendCtx, cfg, msg)
	if err == nil && delivered > 0 {
		if delivered > len(deliveries) {
			// Channel-reported count cannot exceed delivery count; if it does, the rendering layer miscalculated,
			// Treat as all delivered and log the issue; better than messing up the records.
			log.Printf("[notify] channel reported delivered count %d exceeds delivery count %d channel=%s, treating as all delivered",
				delivered, len(deliveries), channel.Kind())
			delivered = len(deliveries)
		}
		sent, rest := deliveries[:delivered], deliveries[delivered:]
		if err := n.pg.MarkDeliveriesSent(ctx, deliveryIDs(sent)); err != nil {
			log.Printf("[notify] failed to mark as delivered channel=%s ids=%v: %v", channel.Kind(), deliveryIDs(sent), err)
		}
		if len(rest) > 0 {
			// This message has reached the channel length limit: the rest is immediately requeued and sent on the next tick.
			// Use DeferDeliveries rather than RescheduleDeliveries — this is not a failure,
			// shouldn't consume retry budget (it was already optimistically +1 on claim, where it gets decremented back).
			if err := n.pg.DeferDeliveries(ctx, deliveryIDs(rest),
				fmt.Sprintf("This message has reached the channel length limit; only the first %d items were delivered, the rest left for the next batch", delivered)); err != nil {
				log.Printf("[notify] failed to queue segmented continuation channel=%s ids=%v: %v", channel.Kind(), deliveryIDs(rest), err)
			}
		}
		return
	}
	if err == nil {
		// The channel neither reported an error nor said how many messages were delivered. Treat as failure (apply backoff),
		// so this delivery isn't repeatedly claimed yet never marked.
		err = fmt.Errorf("Channel did not report delivered count (delivered=%d)", delivered)
	}

	// Failure handling is decided **per item**, rather than based on the batch's maximum attempt count.
	//
	// It used to be rejected wholesale by `if maxAttempts(deliveries) >= MaxNotifyAttempts`, but within a batch
	// The attempt counts of each item are not the same: an old delivery that has already been retried twice (attempts=2) will affect the same batch
	// Brand-new deliveries (attempts=1) are dragged into failed together — the new vulnerability is permanently lost without a single retry being used,
	// This is the exact opposite of the original intent of "not letting old rows drag new rows down."
	permanent := notify.IsPermanent(err)
	var failIDs, exhaustedIDs []int64
	byDelay := map[time.Duration][]int64{}
	for _, dl := range deliveries {
		switch {
		case permanent:
			failIDs = append(failIDs, dl.ID)
		case dl.Attempts >= db.MaxNotifyAttempts:
			exhaustedIDs = append(exhaustedIDs, dl.ID)
		default:
			delay := notifyBackoff[min(dl.Attempts, len(notifyBackoff)-1)]
			byDelay[delay] = append(byDelay[delay], dl.ID)
		}
	}

	if len(failIDs) > 0 {
		if fErr := n.pg.FailDeliveries(ctx, failIDs, err.Error()); fErr != nil {
			log.Printf("[notify] error marking failed status channel=%s ids=%v: %v", channel.Kind(), failIDs, fErr)
		}
	}
	if len(exhaustedIDs) > 0 {
		reason := fmt.Sprintf("Still failed after %d retries: %s", db.MaxNotifyAttempts, err)
		if fErr := n.pg.FailDeliveries(ctx, exhaustedIDs, reason); fErr != nil {
			log.Printf("[notify] error marking failed status channel=%s ids=%v: %v", channel.Kind(), exhaustedIDs, fErr)
		}
	}
	// Reorder by delay grouping: only 3 backoff tiers, so the number of groups is naturally small; no need to send once per item
	// UPDATE (that would cause a batch of 500 items to produce 500 round trips).
	for delay, group := range byDelay {
		if rErr := n.pg.RescheduleDeliveries(ctx, group, delay, err.Error()); rErr != nil {
			log.Printf("[notify] reschedule delivery failed channel=%s ids=%v: %v", channel.Kind(), group, rErr)
		}
	}
	if len(failIDs)+len(exhaustedIDs) > 0 {
		log.Printf("[notify] delivery failed channel=%d kind=%s permanent failures=%d retries exhausted=%d pending retry=%d: %s",
			deliveries[0].ChannelID, channel.Kind(), len(failIDs), len(exhaustedIDs), len(byDelay), err)
	}
}

// excludeDeliveries returns those in all that are not in keep (compared by pointer identity).
// Used to find deliveries that "failed to enter messages" — they must be explicitly handled and cannot be left in a gray area.
func excludeDeliveries(all, keep []*db.NotificationDelivery) []*db.NotificationDelivery {
	inKeep := make(map[*db.NotificationDelivery]bool, len(keep))
	for _, dl := range keep {
		inKeep[dl] = true
	}
	var out []*db.NotificationDelivery
	for _, dl := range all {
		if !inKeep[dl] {
			out = append(out, dl)
		}
	}
	return out
}

// adapt gets the channel implementation and parses its config.
// Returning ok=false means the type is not registered; delivery should fail directly rather than retry indefinitely.
func (n *Notifier) adapt(ch *db.NotificationChannel) (notify.Channel, map[string]any, bool) {
	channel, ok := notify.Get(ch.Kind)
	if !ok {
		return nil, nil, false
	}
	var cfg map[string]any
	if len(ch.Config) > 0 {
		// When config parsing fails, provide an empty map: the channel's own Validate will report "which field is missing",
		// That error is more helpful for guiding the user to fix it than a JSON parse error.
		_ = json.Unmarshal(ch.Config, &cfg)
	}
	if cfg == nil {
		cfg = map[string]any{}
	}
	return channel, cfg, true
}

// renderSingle renders a single vulnerability message.
func (n *Notifier) renderSingle(ctx context.Context, dl *db.NotificationDelivery, baseURL string) (notify.Message, error) {
	snap, err := parseSnapshot(dl)
	if err != nil {
		return notify.Message{}, err
	}
	item, err := n.itemFor(ctx, snap, baseURL)
	if err != nil {
		return notify.Message{}, err
	}
	return notify.Message{Items: []notify.Item{item}, HomeURL: baseURL}, nil
}

// renderBatch renders the summary message. Parse snapshots one by one—if a single one is bad, skip only that one,
// so it doesn't sink the whole batch summary.
//
// Return value included and msg.Items are **strictly one-to-one** (i-th delivery ↔ i-th item).
// This correspondence is a hard requirement: the caller decides the first K deliveries based on "the channel reported it accepted the first K items"
// mark as delivered. If bad snapshots are skipped here without removing the skipped deliveries from included,
// The indices will be misaligned—bad entries that should fail will be marked as delivered, while good entries are misjudged as undelivered.
// Broken ones are explicitly marked failed by the caller, see stepDigest.
func (n *Notifier) renderBatch(ctx context.Context, deliveries []*db.NotificationDelivery, baseURL string, windowMinutes int) (notify.Message, []*db.NotificationDelivery, error) {
	items := make([]notify.Item, 0, len(deliveries))
	included := make([]*db.NotificationDelivery, 0, len(deliveries))
	for _, dl := range deliveries {
		snap, err := parseSnapshot(dl)
		if err != nil {
			// Bad snapshots don't go into messages or into included—handling them is the caller's responsibility
			// (Explicitly mark as failed instead of sneaking it in as "delivered").
			log.Printf("[notify] skipping unparseable snapshot in aggregation batch delivery=%d: %v", dl.ID, err)
			continue
		}
		item, err := n.itemFor(ctx, snap, baseURL)
		if err != nil {
			return notify.Message{}, nil, err
		}
		items = append(items, item)
		included = append(included, dl)
	}
	if len(items) == 0 {
		return notify.Message{}, nil, fmt.Errorf("All %d deliveries in summary batch could not be parsed", len(deliveries))
	}
	return notify.Message{
		Items:         items,
		Batch:         true,
		WindowMinutes: windowMinutes,
		HomeURL:       baseURL,
	}, included, nil
}

// itemFor renders the event snapshot into a pending push item, and also resolves asset names and detail backlinks.
func (n *Notifier) itemFor(ctx context.Context, snap notify.Snapshot, baseURL string) (notify.Item, error) {
	assets, err := n.pg.NotificationAssetNames(ctx, snap.AssetIDs)
	if err != nil {
		// Asset name resolution failure should not block the push: not reading the name is much less severe than not receiving the notification,
		// It's just one less asset line in the message.
		log.Printf("[notify] Failed to parse asset name finding=%d: %v", snap.FindingID, err)
	}
	item := notify.Item{
		FindingID:  snap.FindingID,
		Name:       snap.Name,
		VulnClass:  snap.VulnClass,
		Severity:   snap.Severity,
		Summary:    snap.Summary,
		Assets:     assets,
		FromStatus: snap.FromStatus,
		ToStatus:   snap.ToStatus,
	}
	if baseURL != "" {
		// See web/src/app/(main)/function/findings/detail/page.tsx for the detail page route,
		// It reads the vulnerability id from the query parameter id.
		item.DetailURL = fmt.Sprintf("%s/function/findings/detail?id=%d", baseURL, snap.FindingID)
	}
	return item, nil
}

// takeTokens takes **at most want** tokens from the channel token bucket and returns the actual number taken.
//
// one token = one message (one HTTP request). In real-time mode, the caller passes as many as it needs;
// In summary mode, an entire batch of vulnerabilities sends only one message; pass 1.
//
// The bucket capacity is the channel's per-minute limit, replenished at a constant rate. ratePerMin<=0 means no rate limiting,
// Return a finite but sufficiently large value to prevent a single round's loop from being stalled by unbounded backlog.
//
// The want cap is necessary: without it, the whole bucket would have to be drained, while the caller also has a per-tick cap,
// Extra tokens taken are both unusable and vanish before the next refill—the accumulated burst capacity is never reachable,
// Even "no pending deliveries this round" still deducts one.
func (n *Notifier) takeTokens(channelID int64, ratePerMin, want int, now time.Time) int {
	if want <= 0 {
		return 0
	}
	if ratePerMin <= 0 {
		return min(want, notifyUnlimitedBurstPerTick)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	b := n.buckets[channelID]
	if b == nil {
		b = &notifyBucket{tokens: float64(ratePerMin), lastFill: now}
		n.buckets[channelID] = b
	}
	// Refill based on actual elapsed time; rate is ratePerMin/60 per second.
	if elapsed := now.Sub(b.lastFill).Seconds(); elapsed > 0 {
		b.tokens = minF(float64(ratePerMin), b.tokens+elapsed*float64(ratePerMin)/60)
		b.lastFill = now
	}
	// Add a tiny epsilon before rounding: the token count is accumulated in floating point, and when filling up in two batches
	// 0.5 + 0.5 may yield 0.9999999999, and direct int() would truncate it to 0—
	// A mathematically full bucket still cannot yield a token. 1e-9 is far smaller than one token and will not let a real deficit slip through.
	take := min(int(b.tokens+1e-9), want)
	if take <= 0 {
		return 0
	}
	b.tokens -= float64(take)
	return take
}

// enabled reads the master switch.
func (n *Notifier) enabled() bool {
	return n.pg.GetBool(settingNotifyEnabled, true)
}

// publicBaseURL returns the external address used for callback links, with the trailing slash removed.
func (n *Notifier) publicBaseURL() string {
	v, ok, err := n.pg.GetSetting(settingNotifyPublicBaseURL)
	if err != nil || !ok {
		return ""
	}
	return trimTrailingSlash(v)
}

// digestInterval returns the digest interval, falling back to the default when invalid or unconfigured.
func (n *Notifier) digestInterval() time.Duration {
	v, ok, err := n.pg.GetSetting(settingNotifyDigestMinutes)
	if err != nil || !ok {
		return time.Duration(notifyDefaultDigestMinutes) * time.Minute
	}
	m := 0
	if _, err := fmt.Sscanf(v, "%d", &m); err != nil || m <= 0 {
		return time.Duration(notifyDefaultDigestMinutes) * time.Minute
	}
	return time.Duration(m) * time.Minute
}

// parseSnapshot parses the snapshot of the event corresponding to the delivery.
func parseSnapshot(dl *db.NotificationDelivery) (notify.Snapshot, error) {
	var snap notify.Snapshot
	if len(dl.Snapshot) == 0 {
		return snap, fmt.Errorf("Event snapshot for delivery %d is empty", dl.ID)
	}
	if err := json.Unmarshal(dl.Snapshot, &snap); err != nil {
		return snap, fmt.Errorf("failed to parse event snapshot for delivery %d: %w", dl.ID, err)
	}
	if snap.Kind == "" {
		// The event type is determined by the event row; the one in the snapshot may have been written by an older version.
		snap.Kind = dl.EventKind
	}
	return snap, nil
}

func deliveryIDs(deliveries []*db.NotificationDelivery) []int64 {
	out := make([]int64, 0, len(deliveries))
	for _, dl := range deliveries {
		out = append(out, dl.ID)
	}
	return out
}

func trimTrailingSlash(s string) string {
	for len(s) > 0 && s[len(s)-1] == '/' {
		s = s[:len(s)-1]
	}
	return s
}

func minF(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}
