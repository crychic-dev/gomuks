// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package hicli

import (
	"context"
	"errors"
	"time"

	"github.com/tidwall/gjson"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"go.mau.fi/gomuks/pkg/hicli/database"
	"go.mau.fi/gomuks/pkg/hicli/jsoncmd"
)

func (h *HiClient) markForgotten(rid id.RoomID) {
	h.leftStateLock.Lock()
	if h.forgottenRooms == nil {
		h.forgottenRooms = make(map[id.RoomID]struct{})
	}
	h.forgottenRooms[rid] = struct{}{}
	delete(h.leaveFallback, rid)
	h.leftStateLock.Unlock()
}

func (h *HiClient) isForgotten(rid id.RoomID) bool {
	h.leftStateLock.RLock()
	_, ok := h.forgottenRooms[rid]
	h.leftStateLock.RUnlock()
	return ok
}

func (h *HiClient) setLeaveFallback(rid id.RoomID, info *database.LeaveInfo) {
	h.leftStateLock.Lock()
	if info == nil {
		delete(h.leaveFallback, rid)
	} else {
		if h.leaveFallback == nil {
			h.leaveFallback = make(map[id.RoomID]*database.LeaveInfo)
		}
		cp := *info
		h.leaveFallback[rid] = &cp
	}
	h.leftStateLock.Unlock()
}

func (h *HiClient) clearLeftState(rid id.RoomID) {
	h.leftStateLock.Lock()
	delete(h.forgottenRooms, rid)
	delete(h.leaveFallback, rid)
	h.leftStateLock.Unlock()
}

// leaveInfoForRoom derives LeaveInfo from the user's own m.room.member state
// event already stored in current_state, falling back to in-memory metadata
// for optimistic /leave or sliding-sync bans that omitted the member event.
func (h *HiClient) leaveInfoForRoom(ctx context.Context, rid id.RoomID) *database.LeaveInfo {
	var fallback *database.LeaveInfo
	h.leftStateLock.RLock()
	if h.leaveFallback != nil && h.leaveFallback[rid] != nil {
		cp := *h.leaveFallback[rid]
		fallback = &cp
	}
	h.leftStateLock.RUnlock()

	if h.Account != nil {
		evt, err := h.DB.CurrentState.Get(ctx, rid, event.StateMember, h.Account.UserID.String())
		if err == nil && evt != nil {
			membership := event.Membership(gjson.GetBytes(evt.Content, "membership").Str)
			if membership == event.MembershipLeave || membership == event.MembershipBan {
				info := &database.LeaveInfo{
					Membership: membership,
					Sender:     evt.Sender,
					Reason:     gjson.GetBytes(evt.Content, "reason").Str,
					Timestamp:  evt.Timestamp.UnixMilli(),
				}
				if fallback != nil && fallback.Membership == event.MembershipBan && info.Membership != event.MembershipBan {
					info.Membership = event.MembershipBan
				}
				return info
			}
		}
	}
	if fallback != nil {
		return fallback
	}
	return &database.LeaveInfo{Membership: event.MembershipLeave}
}

func (h *HiClient) populateArchivedRooms(ctx context.Context, rooms []*database.Room) {
	for _, r := range rooms {
		if r != nil {
			r.Leave = h.leaveInfoForRoom(ctx, r.ID)
		}
	}
}

// Sliding lists and resumed v3 syncs only deliver membership transitions. Fetch
// the left snapshot without advancing either sync cursor or processing to-device data.
func (h *HiClient) addLeftSnapshot(ctx context.Context, resp *mautrix.RespSync) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	const filter = `{"presence":{"types":[]},"account_data":{"types":[]},"room":{"include_leave":true,"account_data":{"types":[]},"ephemeral":{"types":[]},"state":{"lazy_load_members":true,"types":["m.room.create","m.room.name","m.room.avatar","m.room.member","m.room.encryption","m.room.canonical_alias"]},"timeline":{"limit":1,"lazy_load_members":true}}}`
	snapshot, err := h.Client.FullSyncRequest(ctx, mautrix.ReqSync{FilterID: filter, SetPresence: event.PresenceOffline})
	if err != nil {
		return err
	}
	if resp.Rooms.Leave == nil {
		resp.Rooms.Leave = make(map[id.RoomID]*mautrix.SyncLeftRoom)
	}
	for rid, left := range snapshot.Rooms.Leave {
		if resp.Rooms.Join[rid] == nil && resp.Rooms.Invite[rid] == nil && resp.Rooms.Leave[rid] == nil {
			resp.Rooms.Leave[rid] = left
		}
	}
	return nil
}

func (h *HiClient) archiveLeftRoom(ctx context.Context, rid id.RoomID, left *mautrix.SyncLeftRoom) (*database.Room, error) {
	if h.ForgetForcedUponLeave.Load() {
		return nil, nil
	}
	room, err := h.DB.Room.Get(ctx, rid)
	if err != nil {
		return nil, err
	}
	var wasArchived bool
	if room != nil {
		wasArchived, err = h.DB.Room.IsArchived(ctx, rid)
		if err != nil {
			return nil, err
		}
	}
	info := &database.LeaveInfo{Membership: event.MembershipLeave}
	var sawSelfLeaveEvent bool
	joined := room != nil
	lists := [][]*event.Event{left.State.Events, left.Timeline.Events}
	if left.StateAfter != nil {
		lists = append(lists, left.StateAfter.Events)
	}
	for _, events := range lists {
		for _, evt := range events {
			if evt.Type.Type != event.StateMember.Type || evt.GetStateKey() != h.Account.UserID.String() {
				continue
			}
			membership := event.Membership(gjson.GetBytes(evt.Content.VeryRaw, "membership").Str)
			if membership == event.MembershipJoin {
				joined = true
				continue
			}
			if membership != event.MembershipLeave && membership != event.MembershipBan {
				continue
			}
			if prev := evt.Unsigned.PrevContent; prev != nil && gjson.GetBytes(prev.VeryRaw, "membership").Str == "join" {
				joined = true
			}
			sawSelfLeaveEvent = true
			info = &database.LeaveInfo{Membership: membership, Sender: evt.Sender, Reason: gjson.GetBytes(evt.Content.VeryRaw, "reason").Str, Timestamp: evt.Timestamp}
		}
	}
	if membership, _ := ctx.Value(slidingMembershipKey{}).(map[id.RoomID]event.Membership); membership[rid] == event.MembershipBan {
		info.Membership = event.MembershipBan
	}
	// A rejected invite or withdrawn knock also appears in rooms.leave.
	if !joined && info.Membership != event.MembershipBan {
		return nil, nil
	}
	if wasArchived {
		cur := h.leaveInfoForRoom(ctx, rid)
		newBan := info.Membership == event.MembershipBan && cur.Membership != event.MembershipBan
		if !newBan && info.Timestamp <= cur.Timestamp {
			room.Leave = cur
			return room, nil
		}
	}
	if room == nil {
		// A /forget may finish before the corresponding /leave sync arrives.
		if h.isForgotten(rid) {
			return nil, nil
		}
		if err = h.DB.Room.CreateRow(ctx, rid); err != nil {
			return nil, err
		}
		room = &database.Room{ID: rid}
	}
	// A limited leave chunk must not clear the previously cached timeline.
	timeline := left.Timeline
	timeline.Limited = false
	if len(timeline.Events) > 0 || len(left.State.Events) > 0 {
		if err = h.processStateAndTimeline(ctx, room, &left.State, &mautrix.SyncEventsList{}, &timeline, &left.Summary, nil, nil, nil, false); err != nil {
			return nil, err
		}
	}
	if err = h.DB.Room.Archive(ctx, rid); err != nil {
		return nil, err
	}
	if !sawSelfLeaveEvent || info.Membership == event.MembershipBan {
		h.setLeaveFallback(rid, info)
	} else {
		h.setLeaveFallback(rid, nil)
	}
	room, err = h.DB.Room.Get(ctx, rid)
	if err != nil || room == nil {
		return room, err
	}
	room.Leave = h.leaveInfoForRoom(ctx, rid)
	return room, nil
}

// ArchiveLeftRoom handles a successful /leave before the membership event arrives.
func (h *HiClient) ArchiveLeftRoom(ctx context.Context, rid id.RoomID) error {
	var room *database.Room
	err := h.DB.DoTxn(ctx, nil, func(ctx context.Context) error {
		current, err := h.DB.Room.Get(ctx, rid)
		if err != nil || current == nil {
			return err
		}
		archived, err := h.DB.Room.IsArchived(ctx, rid)
		if err != nil || archived {
			return err
		}
		if err = h.DB.Room.Archive(ctx, rid); err != nil {
			return err
		}
		room, err = h.DB.Room.Get(ctx, rid)
		return err
	})
	if err == nil && room != nil {
		h.setLeaveFallback(rid, &database.LeaveInfo{Membership: event.MembershipLeave, Sender: h.Account.UserID})
		room.Leave = h.leaveInfoForRoom(ctx, rid)
		h.EventHandler(&jsoncmd.SyncComplete{LeftRooms: []id.RoomID{rid}, ArchivedRooms: []*database.Room{room}})
	}
	return err
}

func (h *HiClient) ForgetRoom(ctx context.Context, rid id.RoomID) error {
	if !h.ForgetForcedUponLeave.Load() {
		if _, err := h.Client.ForgetRoom(ctx, rid); err != nil && !errors.Is(err, mautrix.MNotFound) {
			return err
		}
	}
	return h.PurgeLeftRoom(ctx, rid)
}

func (h *HiClient) PurgeLeftRoom(ctx context.Context, rid id.RoomID) error {
	err := h.DB.DoTxn(ctx, nil, func(ctx context.Context) error {
		return h.DB.Room.Delete(ctx, rid)
	})
	if err == nil {
		h.markForgotten(rid)
		h.EventHandler(&jsoncmd.SyncComplete{LeftRooms: []id.RoomID{rid}})
	}
	return err
}
