package slidingsync

import (
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

// ToRespSync maps a sliding sync response onto the /v3/sync shape so existing
// sync processing can consume it. nextBatch is copied through unchanged because
// pos is not a /v3/sync token. Deleted-state stubs have no /v3 equivalent and are
// returned separately.
func ToRespSync(resp *Response, nextBatch string) (out *mautrix.RespSync, stubs map[id.RoomID][]*event.Event) {
	out = &mautrix.RespSync{
		NextBatch: nextBatch,
		Rooms: mautrix.RespSyncRooms{
			Join:   make(map[id.RoomID]*mautrix.SyncJoinedRoom),
			Invite: make(map[id.RoomID]*mautrix.SyncInvitedRoom),
			Leave:  make(map[id.RoomID]*mautrix.SyncLeftRoom),
		},
	}
	for roomID, room := range resp.Rooms {
		state, roomStubs := splitStubs(room.RequiredState)
		if len(roomStubs) > 0 {
			if stubs == nil {
				stubs = make(map[id.RoomID][]*event.Event)
			}
			stubs[roomID] = roomStubs
		}
		timeline := mautrix.SyncTimeline{
			SyncEventsList: mautrix.SyncEventsList{Events: room.Timeline},
			// An expanded timeline repeats already stored events with older ones
			// before them, so it replaces the stored timeline like a gap does.
			Limited:   room.Limited || room.ExpandedTimeline,
			PrevBatch: room.PrevBatch,
		}
		switch room.Membership {
		case event.MembershipInvite, event.MembershipKnock:
			out.Rooms.Invite[roomID] = &mautrix.SyncInvitedRoom{
				State: mautrix.SyncEventsList{Events: room.StrippedState},
			}
		case event.MembershipLeave, event.MembershipBan:
			out.Rooms.Leave[roomID] = &mautrix.SyncLeftRoom{
				Summary:  room.summary(),
				State:    mautrix.SyncEventsList{Events: state},
				Timeline: timeline,
			}
		default:
			out.Rooms.Join[roomID] = &mautrix.SyncJoinedRoom{
				Summary:  room.summary(),
				State:    mautrix.SyncEventsList{Events: state},
				Timeline: timeline,
			}
		}
	}
	ext := resp.Extensions
	if ext.ToDevice != nil {
		out.ToDevice.Events = ext.ToDevice.Events
	}
	if ext.E2EE != nil {
		out.DeviceLists = ext.E2EE.DeviceLists
		out.DeviceOTKCount = ext.E2EE.DeviceOTKCount
		out.FallbackKeys = ext.E2EE.DeviceUnusedFallbackKeyTypes
	}
	if ext.AccountData != nil {
		out.AccountData.Events = ext.AccountData.Global
		for roomID, evts := range ext.AccountData.Rooms {
			if room := joinedRoom(out, roomID); room != nil {
				room.AccountData.Events = append(room.AccountData.Events, evts...)
			}
		}
	}
	addEphemeral(out, ext.Receipts, event.EphemeralEventReceipt)
	addEphemeral(out, ext.Typing, event.EphemeralEventTyping)
	return out, stubs
}

func (room *RoomResult) summary() mautrix.LazyLoadSummary {
	summary := mautrix.LazyLoadSummary{
		JoinedMemberCount:  room.JoinedCount,
		InvitedMemberCount: room.InvitedCount,
	}
	for _, hero := range room.Heroes {
		summary.Heroes = append(summary.Heroes, hero.UserID)
	}
	return summary
}

func splitStubs(evts []*event.Event) (state, stubs []*event.Event) {
	for _, evt := range evts {
		if IsStateStub(evt) {
			stubs = append(stubs, evt)
		} else {
			state = append(state, evt)
		}
	}
	return state, stubs
}

// joinedRoom returns the joined entry for roomID, creating an empty one when the
// room only appears in extensions, as /v3/sync does for ephemeral-only updates.
// Rooms that are invited or left in this response have no joined entry.
func joinedRoom(out *mautrix.RespSync, roomID id.RoomID) *mautrix.SyncJoinedRoom {
	if room, ok := out.Rooms.Join[roomID]; ok {
		return room
	}
	if _, ok := out.Rooms.Invite[roomID]; ok {
		return nil
	}
	if _, ok := out.Rooms.Leave[roomID]; ok {
		return nil
	}
	room := &mautrix.SyncJoinedRoom{}
	out.Rooms.Join[roomID] = room
	return room
}

func addEphemeral(out *mautrix.RespSync, ext *RoomEventsResponse, evtType event.Type) {
	if ext == nil {
		return
	}
	for roomID, evt := range ext.Rooms {
		if evt == nil {
			continue
		}
		if room := joinedRoom(out, roomID); room != nil {
			evt.Type = evtType
			evt.RoomID = roomID
			room.Ephemeral.Events = append(room.Ephemeral.Events, evt)
		}
	}
}
