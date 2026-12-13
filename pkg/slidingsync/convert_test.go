package slidingsync

import (
	"encoding/json"
	"testing"

	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

func TestToRespSync(t *testing.T) {
	var resp Response
	err := json.Unmarshal([]byte(`{
		"pos": "p1",
		"rooms": {
			"!j:x": {
				"membership": "join",
				"heroes": [{"user_id": "@b:x"}],
				"joined_count": 2,
				"required_state": [
					{"type": "m.room.create", "state_key": "", "sender": "@a:x", "content": {}},
					{"type": "m.room.topic", "state_key": ""}
				],
				"timeline": [{"type": "m.room.message", "sender": "@a:x", "event_id": "$1", "content": {"body": "hi"}}],
				"limited": true,
				"prev_batch": "pb"
			},
			"!i:x": {"membership": "invite", "stripped_state": [{"type": "m.room.name", "state_key": "", "sender": "@a:x", "content": {"name": "n"}}]},
			"!l:x": {"membership": "ban"}
		},
		"extensions": {
			"to_device": {"next_batch": "td2", "events": [{"type": "m.room_key", "sender": "@a:x", "content": {}}]},
			"e2ee": {"device_lists": {"changed": ["@b:x"]}, "device_one_time_keys_count": {"signed_curve25519": 5}},
			"account_data": {"global": [{"type": "m.direct", "content": {}}], "rooms": {"!i:x": [{"type": "m.tag", "content": {}}]}},
			"typing": {"rooms": {"!e:x": {"content": {"user_ids": ["@b:x"]}}}}
		}
	}`), &resp)
	if err != nil {
		t.Fatal(err)
	}
	out, stubs := ToRespSync(&resp, "v3token")
	if out.NextBatch != "v3token" {
		t.Errorf("next_batch = %q", out.NextBatch)
	}
	j := out.Rooms.Join["!j:x"]
	if j == nil || len(j.State.Events) != 1 || !j.Timeline.Limited || j.Timeline.PrevBatch != "pb" || len(j.Timeline.Events) != 1 {
		t.Fatalf("joined room = %+v", j)
	}
	if len(j.Summary.Heroes) != 1 || *j.Summary.JoinedMemberCount != 2 {
		t.Errorf("summary = %+v", j.Summary)
	}
	if len(stubs[id.RoomID("!j:x")]) != 1 {
		t.Errorf("stubs = %v", stubs)
	}
	expanded, _ := ToRespSync(&Response{Rooms: map[id.RoomID]*RoomResult{"!x:x": {ExpandedTimeline: true}}}, "")
	if !expanded.Rooms.Join["!x:x"].Timeline.Limited {
		t.Error("expanded timeline not treated as limited")
	}
	if len(out.Rooms.Invite["!i:x"].State.Events) != 1 || out.Rooms.Leave["!l:x"] == nil {
		t.Error("invite or ban not mapped")
	}
	if _, ok := out.Rooms.Join["!i:x"]; ok {
		t.Error("account data created joined entry for invited room")
	}
	e := out.Rooms.Join["!e:x"]
	if e == nil || len(e.Ephemeral.Events) != 1 || e.Ephemeral.Events[0].Type != event.EphemeralEventTyping {
		t.Errorf("typing-only room = %+v", e)
	}
	if len(out.ToDevice.Events) != 1 || out.DeviceOTKCount.SignedCurve25519 != 5 || len(out.DeviceLists.Changed) != 1 || len(out.AccountData.Events) != 1 {
		t.Error("extensions not mapped")
	}
}
