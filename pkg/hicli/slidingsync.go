package hicli

import (
	"context"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/ptr"
	"maunium.net/go/mautrix/event"

	"go.mau.fi/gomuks/pkg/slidingsync"
)

const (
	slidingConnID      = "hicli"
	slidingPollTimeout = 30 * time.Second
	// Matches the /v3/sync filter in hiSyncer.GetFilterJSON.
	slidingTimelineLimit = 100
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
	// After a failure, return immediately so the sync status recovers without waiting for new events.
	failing := true
	for {
		resp, err := h.slidingConn.Sync(ctx, h.slidingRequest(cursors, failing))
		if ctx.Err() != nil {
			return ctx.Err()
		} else if slidingsync.IsUnknownPos(err) {
			log.Warn().Msg("Sliding sync connection expired, starting a new one")
			cursors.Pos = ""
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
		v3Resp, stubs := slidingsync.ToRespSync(resp, h.Account.NextBatch)
		if len(stubs) > 0 {
			log.Warn().Int("rooms", len(stubs)).Msg("Ignoring deleted state entries from sliding sync")
		}
		if err = syncer.ProcessResponse(ctx, v3Resp, cursors.Pos); err != nil {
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

func (h *HiClient) slidingRequest(cursors slidingsync.Cursors, immediate bool) *slidingsync.Request {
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
	if h.VerificationState.IsVerified {
		req.Lists = map[string]slidingsync.ListConfig{
			"all": {RoomConfig: slidingsync.RoomConfig{
				TimelineLimit: slidingTimelineLimit,
				RequiredState: slidingsync.RequiredState{
					Include:     []slidingsync.StateMatcher{{}},
					LazyMembers: true,
				},
			}},
		}
	}
	return req
}
