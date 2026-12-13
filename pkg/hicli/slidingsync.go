package hicli

import (
	"context"
	"slices"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/ptr"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"go.mau.fi/gomuks/pkg/slidingsync"
)

// The list and subscription settings follow Element X (matrix-rust-sdk RoomListService).
const (
	slidingConnID      = "hicli"
	slidingListName    = "all"
	slidingPollTimeout = 30 * time.Second
	// The all list keeps one event per room. The recent list gives the most
	// active rooms enough history for previews and unread counts, as suggested
	// in MSC4186 under "Changes to timeline_limit".
	slidingListTimelineLimit         = 1
	slidingRecentListName            = "recent"
	slidingRecentRooms               = 100
	slidingRecentTimelineLimit       = 20
	slidingSubscriptionTimelineLimit = 20
	slidingFirstBatch                = 20
	slidingBatch                     = 100
	// After this long without a response, catching up the whole window at once
	// would be slow, so the window starts over from the first batch.
	slidingRecoverAfter = 30 * time.Minute
)

// slidingLazyWildcardState lists the state hicli and its clients read, for servers
// that cannot combine all state with lazy-loaded members. Unlisted types are not
// synced there.
var slidingLazyWildcardState = func() []slidingsync.StateMatcher {
	anyKey := []event.Type{
		event.StateSpaceChild, event.StateSpaceParent, event.StateElementFunctionalMembers,
		event.StateMSC4391BotCommand,
		{Type: "m.room.image_pack", Class: event.StateEventType},
		{Type: "im.ponies.room_emotes", Class: event.StateEventType},
	}
	emptyKey := []event.Type{
		event.StateCreate, event.StateRoomName, event.StateRoomAvatar, event.StateTopic,
		event.StateCanonicalAlias, event.StatePowerLevels, event.StateJoinRules,
		event.StateHistoryVisibility, event.StateGuestAccess, event.StateEncryption,
		event.StateTombstone, event.StatePinnedEvents, event.StateServerACL,
	}
	matchers := make([]slidingsync.StateMatcher, 0, len(anyKey)+len(emptyKey))
	for _, t := range anyKey {
		matchers = append(matchers, slidingsync.StateMatcher{Type: &t.Type})
	}
	for _, t := range emptyKey {
		matchers = append(matchers, slidingsync.StateMatcher{Type: &t.Type, StateKey: ptr.Ptr("")})
	}
	return matchers
}()

func (h *HiClient) useSlidingSync() bool {
	return h.SlidingCursors != nil && h.Client.SpecVersions.Supports(slidingsync.Feature)
}

func (h *HiClient) runSync(ctx context.Context) error {
	if h.useSlidingSync() {
		return h.runSlidingSync(ctx)
	}
	return h.Client.SyncWithContext(ctx)
}

// The v3 shape has no membership field for a ban without a member event,
// and extensions alone do not imply a join.
type slidingMembershipKey struct{}

func (h *HiClient) runSlidingSync(ctx context.Context) error {
	log := zerolog.Ctx(ctx)
	// Use the configured syncer so wrappers installed by the embedding app still see every response.
	syncer := h.Client.Syncer
	cursors, err := h.SlidingCursors.Load()
	if err != nil {
		return err
	}
	log.Info().Bool("resuming", cursors.Pos != "").Msg("Using sliding sync")
	if h.slidingConn == nil {
		h.slidingConn = &slidingsync.Conn{Client: h.Client, LazyWildcardState: slidingLazyWildcardState}
	}
	window := slidingsync.Window{First: slidingFirstBatch, Batch: slidingBatch}
	resetWindow := func() {
		window.Reset()
		if h.VerificationState.IsVerified {
			// Report loading before the first response, whose count is not known yet.
			h.slidingProgress.Store(&SlidingProgress{})
		}
	}
	resetWindow()
	lastResponse := time.Now()
	// After a failure, return immediately so the sync status recovers without waiting for new events.
	failing := true
	for {
		if time.Since(lastResponse) > slidingRecoverAfter {
			resetWindow()
		}
		// Unverified devices send no list, so there is no window to grow.
		growing := h.VerificationState.IsVerified && window.Growing()
		// The first request only fetches the first batch so the room list appears quickly.
		_, listed := window.Progress()
		req := h.slidingRequest(cursors, failing || growing, window.Range(), listed > 0)
		reqCtx, cancelReq := context.WithCancel(ctx)
		// Resubscribing cancels requests on purpose, which mautrix logs as a
		// warning with the whole body. Real failures still reach OnFailedSync.
		reqCtx = log.Level(zerolog.ErrorLevel).WithContext(reqCtx)
		h.setSlidingRequestCancel(cancelReq)
		resp, err := h.slidingConn.Sync(reqCtx, req)
		h.setSlidingRequestCancel(nil)
		resubscribed := reqCtx.Err() != nil
		cancelReq()
		if ctx.Err() != nil {
			return ctx.Err()
		} else if resubscribed {
			// Subscriptions changed mid-request; resend with the same pos and drop any response.
			continue
		} else if slidingsync.IsUnknownPos(err) {
			log.Warn().Msg("Sliding sync connection expired, starting a new one")
			cursors.Pos = ""
			resetWindow()
			continue
		} else if err != nil {
			failing = true
			delay, fatalErr := syncer.OnFailedSync(nil, err)
			if fatalErr != nil {
				return fatalErr
			} else if delay <= 0 {
				continue
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
			}
			continue
		}
		failing = false
		lastResponse = time.Now()
		v3Resp, stubs := slidingsync.ToRespSync(resp, h.Account.NextBatch)
		if len(stubs) > 0 {
			log.Warn().Int("rooms", len(stubs)).Msg("Ignoring deleted state entries from sliding sync")
		}
		// Update progress first so the event handlers of this response already see it.
		if list, ok := resp.Lists[slidingListName]; ok {
			window.Update(list.Count)
			covered, count := window.Progress()
			h.slidingProgress.Store(&SlidingProgress{Covered: covered, Total: count, Done: !window.Growing()})
		}
		membership := make(map[id.RoomID]event.Membership, len(resp.Rooms))
		for rid, room := range resp.Rooms {
			membership[rid] = room.Membership
		}
		syncCtx := context.WithValue(ctx, slidingMembershipKey{}, membership)
		if err = syncer.ProcessResponse(syncCtx, v3Resp, cursors.Pos); err != nil {
			return err
		}
		cursors.Pos = resp.Pos
		if resp.Extensions.ToDevice != nil {
			cursors.ToDeviceSince = resp.Extensions.ToDevice.NextBatch
		}
		if err = h.SlidingCursors.Save(cursors); err != nil {
			return err
		}
	}
}

// SetSlidingSubscriptions sets the rooms that sync with a longer timeline, such
// as the room the user has open. A request in flight is resent right away.
func (h *HiClient) SetSlidingSubscriptions(roomIDs []id.RoomID) {
	h.slidingLock.Lock()
	defer h.slidingLock.Unlock()
	if slices.Equal(h.slidingSubscriptions, roomIDs) {
		return
	}
	h.slidingSubscriptions = slices.Clone(roomIDs)
	if h.slidingRequestCancel != nil {
		h.slidingRequestCancel()
	}
}

func (h *HiClient) setSlidingRequestCancel(cancel context.CancelFunc) {
	h.slidingLock.Lock()
	h.slidingRequestCancel = cancel
	h.slidingLock.Unlock()
}

// SlidingProgress reports how much of the room list sliding sync has loaded.
// Total is zero until the first response reports the room count.
type SlidingProgress struct {
	Covered int
	Total   int
	Done    bool
}

// SlidingProgress returns the room list loading progress, or nil when sliding
// sync is not loading a room list.
func (h *HiClient) SlidingProgress() *SlidingProgress {
	return h.slidingProgress.Load()
}

func (h *HiClient) slidingRequest(cursors slidingsync.Cursors, immediate bool, listRange *[2]int, withRecent bool) *slidingsync.Request {
	req := &slidingsync.Request{
		ConnID:      slidingConnID,
		Pos:         cursors.Pos,
		SetPresence: h.Client.SyncPresence,
		Extensions: &slidingsync.ExtensionsRequest{
			ToDevice:    &slidingsync.ToDeviceRequest{Enabled: true, Since: cursors.ToDeviceSince},
			E2EE:        &slidingsync.ExtensionToggle{Enabled: true},
			AccountData: &slidingsync.ExtensionToggle{Enabled: true},
			Receipts:    &slidingsync.ExtensionToggle{Enabled: true},
			Typing:      &slidingsync.ExtensionToggle{Enabled: true},
		},
	}
	if !immediate {
		req.Timeout = int(slidingPollTimeout.Milliseconds())
	}
	// Unverified devices only sync encryption data, like the /v3 filter.
	if !h.VerificationState.IsVerified {
		return req
	}
	allState := slidingsync.RequiredState{Include: []slidingsync.StateMatcher{{}}, LazyMembers: true}
	req.Lists = map[string]slidingsync.ListConfig{
		slidingListName: {
			RoomConfig: slidingsync.RoomConfig{TimelineLimit: slidingListTimelineLimit, RequiredState: allState},
			Range:      listRange,
		},
	}
	if withRecent {
		req.Lists[slidingRecentListName] = slidingsync.ListConfig{
			RoomConfig: slidingsync.RoomConfig{TimelineLimit: slidingRecentTimelineLimit, RequiredState: allState},
			Range:      &[2]int{0, slidingRecentRooms - 1},
		}
	}
	h.slidingLock.Lock()
	defer h.slidingLock.Unlock()
	if len(h.slidingSubscriptions) > 0 {
		req.RoomSubscriptions = make(map[id.RoomID]slidingsync.RoomConfig, len(h.slidingSubscriptions))
		for _, roomID := range h.slidingSubscriptions {
			req.RoomSubscriptions[roomID] = slidingsync.RoomConfig{
				TimelineLimit: slidingSubscriptionTimelineLimit,
				RequiredState: allState,
			}
		}
	}
	return req
}
