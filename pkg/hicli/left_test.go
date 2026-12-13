//go:build cgo

// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package hicli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"go.mau.fi/gomuks/pkg/hicli/database"
	"go.mau.fi/gomuks/pkg/hicli/jsoncmd"
)

func leftClient(t *testing.T) (*HiClient, context.Context, *jsoncmd.SyncComplete) {
	h := newSendTestServer(t).client
	if err := h.CryptoStore.DB.Upgrade(t.Context()); err != nil {
		t.Fatal(err)
	}
	sc := &jsoncmd.SyncComplete{Rooms: make(map[id.RoomID]*jsoncmd.SyncRoom)}
	return h, context.WithValue(t.Context(), syncContextKey, &syncContext{evt: sc}), sc
}

func TestLeftRoomSync(t *testing.T) {
	h, ctx, sc := leftClient(t)
	var left mautrix.SyncLeftRoom
	if err := json.Unmarshal([]byte(`{"timeline":{"limited":true,"prev_batch":"abc","events":[{"type":"m.room.message","event_id":"$m","origin_server_ts":100,"sender":"@m:x","content":{"msgtype":"m.text","body":"test"}},{"type":"m.room.member","state_key":"@test:example.org","event_id":"$l","origin_server_ts":123,"sender":"@m:x","content":{"membership":"ban","reason":"spam"}}]}}`), &left); err != nil {
		t.Fatal(err)
	}
	if err := h.processSyncLeftRoom(ctx, sendTestRoom, &left); err != nil {
		t.Fatal(err)
	}
	if len(sc.Rooms) != 0 || len(sc.ArchivedRooms) != 1 || len(sc.LeftRooms) != 1 {
		t.Fatalf("unexpected payload: %+v", sc)
	}
	info := sc.ArchivedRooms[0].Leave
	if info.Membership != event.MembershipBan || info.Reason != "spam" || info.Timestamp != 123 || info.Sender != "@m:x" {
		t.Fatalf("wrong metadata: %+v", info)
	}
	if joined, err := h.DB.Room.GetBySortTS(ctx, time.Now(), 10); err != nil || len(joined) > 0 {
		t.Fatalf("joined: %v %v", joined, err)
	}
	if archived, err := h.DB.Room.GetArchivedSince(ctx, 0); err != nil || len(archived) != 1 {
		t.Fatalf("archive: %v %v", archived, err)
	}
	if msgs, err := h.DB.Timeline.Get(ctx, sendTestRoom, 10, 0); err != nil || len(msgs) != 2 {
		t.Fatalf("history: %v %v", msgs, err)
	}
	if err := h.processSyncJoinedRoom(ctx, sendTestRoom, &mautrix.SyncJoinedRoom{}); err != nil {
		t.Fatal(err)
	}
	if archived, err := h.DB.Room.IsArchived(ctx, sendTestRoom); err != nil || archived {
		t.Fatalf("rejoin still archived: %v %v", archived, err)
	}
	if err := h.ArchiveLeftRoom(ctx, sendTestRoom); err != nil {
		t.Fatal(err)
	}
	if err := h.ForgetRoom(ctx, sendTestRoom); err != nil {
		t.Fatal(err)
	}
	if msgs, err := h.DB.Timeline.Get(ctx, sendTestRoom, 10, 0); err != nil || len(msgs) != 0 {
		t.Fatalf("forgotten history: %v %v", msgs, err)
	}
	if err := h.processSyncLeftRoom(ctx, sendTestRoom, &left); err != nil {
		t.Fatal(err)
	}
	if r, err := h.DB.Room.Get(ctx, sendTestRoom); err != nil || r != nil {
		t.Fatalf("resurrected: %v %v", r, err)
	}
	if err := h.processSyncJoinedRoom(ctx, sendTestRoom, &mautrix.SyncJoinedRoom{}); err != nil {
		t.Fatal(err)
	}
	if h.isForgotten(sendTestRoom) {
		t.Fatal("forgotten flag lingered after rejoin")
	}
}

func TestSlidingBanAndExtension(t *testing.T) {
	h, ctx, sc := leftClient(t)
	ctx = context.WithValue(ctx, slidingMembershipKey{}, map[id.RoomID]event.Membership{sendTestRoom: event.MembershipBan})
	if err := h.processSyncLeftRoom(ctx, sendTestRoom, &mautrix.SyncLeftRoom{}); err != nil {
		t.Fatal(err)
	}
	if len(sc.ArchivedRooms) != 1 || sc.ArchivedRooms[0].Leave.Membership != event.MembershipBan {
		t.Fatal("lost ban")
	}
	ctx = context.WithValue(ctx, slidingMembershipKey{}, map[id.RoomID]event.Membership{})
	if err := h.processSyncJoinedRoom(ctx, sendTestRoom, &mautrix.SyncJoinedRoom{}); err != nil {
		t.Fatal(err)
	}
	if room, err := h.DB.Room.GetJoined(ctx, sendTestRoom); err != nil || room != nil {
		t.Fatalf("extension restored room: %v %v", room, err)
	}
}

func TestNonArchivedLeaves(t *testing.T) {
	h, ctx, sc := leftClient(t)
	if err := h.processSyncLeftRoom(ctx, "!rejected:x", &mautrix.SyncLeftRoom{}); err != nil {
		t.Fatal(err)
	}
	h.ForgetForcedUponLeave.Store(true)
	if err := h.processSyncLeftRoom(ctx, sendTestRoom, &mautrix.SyncLeftRoom{}); err != nil {
		t.Fatal(err)
	}
	if len(sc.LeftRooms) != 2 || len(sc.ArchivedRooms) != 0 {
		t.Fatalf("unexpected payload: %+v", sc)
	}
	if r, err := h.DB.Room.Get(ctx, sendTestRoom); err != nil || r != nil {
		t.Fatalf("not forgotten: %v %v", r, err)
	}
}

func TestLeftSnapshotAndForgetErrors(t *testing.T) {
	h, ctx, sc := leftClient(t)
	const rid = id.RoomID("!old:x")
	if err := h.DB.Room.Delete(ctx, rid); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/sync") {
			var filter mautrix.Filter
			if err := json.Unmarshal([]byte(r.URL.Query().Get("filter")), &filter); err != nil || filter.Room == nil || !filter.Room.IncludeLeave {
				t.Error("missing include_leave")
			}
			_, _ = w.Write([]byte(`{"rooms":{"leave":{"!old:x":{"timeline":{"events":[{"type":"m.room.member","state_key":"@test:example.org","event_id":"$kick","sender":"@mod:x","origin_server_ts":210,"content":{"membership":"leave","reason":"reason"},"unsigned":{"prev_content":{"membership":"join"}}}]}}}}}`))
			return
		}
		if strings.Contains(r.URL.Path, "old:x") {
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"errcode":"M_NOT_FOUND"}`))
			return
		}
		w.WriteHeader(403)
		_, _ = w.Write([]byte(`{"errcode":"M_FORBIDDEN"}`))
	}))
	defer server.Close()
	var err error
	h.Client, err = mautrix.NewClient(server.URL, h.Account.UserID, "token")
	if err != nil {
		t.Fatal(err)
	}
	resp := &mautrix.RespSync{}
	if err = h.addLeftSnapshot(ctx, resp); err != nil {
		t.Fatal(err)
	}
	if resp.Rooms.Leave[rid] == nil {
		t.Fatal("missing snapshot")
	}
	if err = h.processSyncLeftRoom(ctx, rid, resp.Rooms.Leave[rid]); err != nil {
		t.Fatal(err)
	}
	if len(sc.ArchivedRooms) != 1 || sc.ArchivedRooms[0].Leave.Sender != "@mod:x" {
		t.Fatal("kick not archived")
	}
	var found bool
	for batch := range h.GetInitialSync(ctx, 50, 0) {
		if len(batch.ArchivedRooms) == 1 && batch.ArchivedRooms[0].ID == rid {
			found = true
		}
	}
	if !found {
		t.Fatal("missing archive on initial sync")
	}
	if err = h.ForgetRoom(ctx, rid); err != nil {
		t.Fatal(err)
	}
	if r, err := h.DB.Room.Get(ctx, rid); err != nil || r != nil {
		t.Fatalf("M_NOT_FOUND did not purge: %v %v", r, err)
	}
	if err = h.ArchiveLeftRoom(ctx, sendTestRoom); err != nil {
		t.Fatal(err)
	}
	if err = h.ForgetRoom(ctx, sendTestRoom); err == nil {
		t.Fatal("forbidden ignored")
	}
	if archived, err := h.DB.Room.IsArchived(ctx, sendTestRoom); err != nil || !archived {
		t.Fatalf("forbidden purged room: %v %v", archived, err)
	}
}

func TestLeftRoomZeroSchemaChangeAndReload(t *testing.T) {
	h, ctx, _ := leftClient(t)
	var ver, compat int
	if err := h.DB.QueryRow(ctx, "SELECT version, compat FROM version").Scan(&ver, &compat); err != nil {
		t.Fatal(err)
	}
	if ver != 33 || compat != 10 {
		t.Fatalf("schema version mutated: got v%d/compat=%d, want v33/compat=10", ver, compat)
	}
	var left mautrix.SyncLeftRoom
	if err := json.Unmarshal([]byte(`{"timeline":{"events":[{"type":"m.room.member","state_key":"@test:example.org","event_id":"$kick","origin_server_ts":456,"sender":"@mod:x","content":{"membership":"leave","reason":"cleaned up"}}]}}`), &left); err != nil {
		t.Fatal(err)
	}
	if err := h.processSyncLeftRoom(ctx, sendTestRoom, &left); err != nil {
		t.Fatal(err)
	}
	// Simulate restart: clear all in-memory maps and reload solely from SQLite.
	h.clearLeftState(sendTestRoom)
	var reloaded *database.Room
	for batch := range h.GetInitialSync(ctx, 50, 0) {
		for _, r := range batch.ArchivedRooms {
			if r.ID == sendTestRoom {
				reloaded = r
			}
		}
	}
	if reloaded == nil || reloaded.Leave == nil {
		t.Fatalf("archived room not reloaded: %+v", reloaded)
	}
	if reloaded.Leave.Membership != event.MembershipLeave || reloaded.Leave.Sender != "@mod:x" || reloaded.Leave.Reason != "cleaned up" || reloaded.Leave.Timestamp != 456 {
		t.Fatalf("wrong reloaded leave info: %+v", reloaded.Leave)
	}
}
