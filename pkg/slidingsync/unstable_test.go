package slidingsync

import (
	"encoding/json"
	"testing"

	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

func TestToUnstableRequest(t *testing.T) {
	rng := [2]int{0, 19}
	invited := true
	out, err := toUnstableRequest(&Request{Lists: map[string]ListConfig{"all": {
		RoomConfig: RoomConfig{TimelineLimit: 5, RequiredState: RequiredState{Include: []StateMatcher{{}}, LazyMembers: true}},
		Range:      &rng,
		Filters:    &RoomFilter{IsInvited: &invited},
	}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(out)
	want := `{"lists":{"all":{"timeline_limit":5,"required_state":[["*","*"],["m.room.member","$LAZY"],["m.room.member","$ME"]],"ranges":[[0,19]],"filters":{"is_invite":true}}}}`
	if string(data) != want {
		t.Errorf("got  %s\nwant %s", data, want)
	}
}

func TestNormalizeUnstableResponse(t *testing.T) {
	data := []byte(`{"pos": "p", "rooms": {
		"!i:x": {"invite_state": [{"type": "m.room.member", "state_key": "@me:x", "sender": "@a:x", "content": {"membership": "invite"}}]},
		"!l:x": {"timeline": [
			{"type": "m.room.member", "state_key": "@me:x", "sender": "@me:x", "content": {"membership": "join"}},
			{"type": "m.room.member", "state_key": "@me:x", "sender": "@a:x", "content": {"membership": "ban"}}
		]},
		"!j:x": {"unstable_expanded_timeline": true, "timeline": [{"type": "m.room.message", "sender": "@a:x", "content": {}}]}
	}}`)
	var resp Response
	if err := json.Unmarshal(data, &resp); err != nil {
		t.Fatal(err)
	}
	if err := normalizeUnstableResponse(data, &resp, "@me:x"); err != nil {
		t.Fatal(err)
	}
	want := map[id.RoomID]event.Membership{"!i:x": event.MembershipInvite, "!l:x": event.MembershipBan, "!j:x": event.MembershipJoin}
	for roomID, m := range want {
		if got := resp.Rooms[roomID].Membership; got != m {
			t.Errorf("%s: membership %s, want %s", roomID, got, m)
		}
	}
	j := resp.Rooms["!j:x"]
	if !j.ExpandedTimeline {
		t.Error("unstable_expanded_timeline not mapped")
	}
	if len(resp.Rooms["!i:x"].StrippedState) != 1 {
		t.Error("invite_state not mapped to stripped_state")
	}
}

func TestToUnstableRequestDefaults(t *testing.T) {
	name := "m.room.name"
	out, err := toUnstableRequest(&Request{Lists: map[string]ListConfig{"all": {
		RoomConfig: RoomConfig{RequiredState: RequiredState{Include: []StateMatcher{{}}, LazyMembers: true}},
	}}}, []StateMatcher{{Type: &name}})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(out)
	want := `{"lists":{"all":{"timeline_limit":0,"required_state":[["m.room.name","*"],["m.room.member","$LAZY"],["m.room.member","$ME"]],"ranges":[[0,2147483647]]}}}`
	if string(data) != want {
		t.Errorf("got  %s\nwant %s", data, want)
	}
}
