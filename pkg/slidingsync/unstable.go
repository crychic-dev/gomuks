package slidingsync

import (
	"encoding/json"
	"errors"
	"math"
	"slices"

	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

// The unstable endpoint, as served by Synapse, still speaks the pre-merge format
// of MSC4186: pos, timeout and set_presence are query parameters, required_state
// is a list of [type, state_key] tuples, lists use "ranges", the invite filter is
// "is_invite", and rooms carry "invite_state" and "unstable_expanded_timeline"
// but no "membership". Lists without "ranges" return no rooms and make Synapse
// 1.167 fail when room extensions are enabled, so a missing range becomes one
// covering every room.

const (
	unstableWildcard    = "*"
	unstableLazyMembers = "$LAZY"
	unstableOwnMember   = "$ME"
)

var errUnstableExclude = errors.New("required_state exclude is not supported by the unstable endpoint")

type unstableRequest struct {
	ConnID            string                           `json:"conn_id,omitzero"`
	Lists             map[string]unstableList          `json:"lists,omitzero"`
	RoomSubscriptions map[id.RoomID]unstableRoomConfig `json:"room_subscriptions,omitzero"`
	Extensions        *ExtensionsRequest               `json:"extensions,omitzero"`
}

type unstableRoomConfig struct {
	TimelineLimit int         `json:"timeline_limit"`
	RequiredState [][2]string `json:"required_state"`
}

type unstableList struct {
	unstableRoomConfig
	Ranges  [][2]int        `json:"ranges,omitzero"`
	Filters *unstableFilter `json:"filters,omitzero"`
}

type unstableFilter struct {
	IsDM         *bool             `json:"is_dm,omitzero"`
	Spaces       []id.RoomID       `json:"spaces,omitzero"`
	IsEncrypted  *bool             `json:"is_encrypted,omitzero"`
	IsInvite     *bool             `json:"is_invite,omitzero"`
	RoomTypes    []*event.RoomType `json:"room_types,omitzero"`
	NotRoomTypes []*event.RoomType `json:"not_room_types,omitzero"`
	Tags         []event.RoomTag   `json:"tags,omitzero"`
	NotTags      []event.RoomTag   `json:"not_tags,omitzero"`
}

func toUnstableRequest(req *Request, lazyWildcard []StateMatcher) (*unstableRequest, error) {
	out := &unstableRequest{ConnID: req.ConnID, Extensions: req.Extensions}
	if len(req.Lists) > 0 {
		out.Lists = make(map[string]unstableList, len(req.Lists))
		for key, list := range req.Lists {
			cfg, err := toUnstableRoomConfig(list.RoomConfig, lazyWildcard)
			if err != nil {
				return nil, err
			}
			ul := unstableList{unstableRoomConfig: cfg, Ranges: [][2]int{{0, math.MaxInt32}}}
			if list.Range != nil {
				ul.Ranges = [][2]int{*list.Range}
			}
			if f := list.Filters; f != nil {
				ul.Filters = &unstableFilter{
					IsDM: f.IsDM, Spaces: f.Spaces, IsEncrypted: f.IsEncrypted, IsInvite: f.IsInvited,
					RoomTypes: f.RoomTypes, NotRoomTypes: f.NotRoomTypes, Tags: f.Tags, NotTags: f.NotTags,
				}
			}
			out.Lists[key] = ul
		}
	}
	if len(req.RoomSubscriptions) > 0 {
		out.RoomSubscriptions = make(map[id.RoomID]unstableRoomConfig, len(req.RoomSubscriptions))
		for roomID, sub := range req.RoomSubscriptions {
			cfg, err := toUnstableRoomConfig(sub, lazyWildcard)
			if err != nil {
				return nil, err
			}
			out.RoomSubscriptions[roomID] = cfg
		}
	}
	return out, nil
}

func toUnstableRoomConfig(cfg RoomConfig, lazyWildcard []StateMatcher) (unstableRoomConfig, error) {
	if len(cfg.RequiredState.Exclude) > 0 {
		return unstableRoomConfig{}, errUnstableExclude
	}
	include := cfg.RequiredState.Include
	if cfg.RequiredState.LazyMembers && len(lazyWildcard) > 0 && slices.Contains(include, StateMatcher{}) {
		include = lazyWildcard
	}
	out := unstableRoomConfig{TimelineLimit: cfg.TimelineLimit, RequiredState: [][2]string{}}
	for _, m := range include {
		out.RequiredState = append(out.RequiredState, [2]string{orWildcard(m.Type), orWildcard(m.StateKey)})
	}
	if cfg.RequiredState.LazyMembers {
		// $ME keeps the user's own membership, which normalizeUnstableResponse reads.
		out.RequiredState = append(out.RequiredState,
			[2]string{event.StateMember.Type, unstableLazyMembers},
			[2]string{event.StateMember.Type, unstableOwnMember},
		)
	}
	return out, nil
}

func orWildcard(s *string) string {
	if s == nil {
		return unstableWildcard
	}
	return *s
}

type unstableRoomFields struct {
	InviteState      []*event.Event `json:"invite_state"`
	ExpandedTimeline bool           `json:"unstable_expanded_timeline"`
}

func normalizeUnstableResponse(data []byte, resp *Response, ownUserID id.UserID) error {
	var raw struct {
		Rooms map[id.RoomID]unstableRoomFields `json:"rooms"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	for roomID, room := range resp.Rooms {
		extra := raw.Rooms[roomID]
		if len(room.StrippedState) == 0 {
			room.StrippedState = extra.InviteState
		}
		room.ExpandedTimeline = room.ExpandedTimeline || extra.ExpandedTimeline
		if room.Membership == "" {
			room.Membership = deriveMembership(room, ownUserID)
		}
	}
	return nil
}

// deriveMembership finds the user's latest membership in the room data. A room
// without a membership change in this response is an update to a joined room.
func deriveMembership(room *RoomResult, ownUserID id.UserID) event.Membership {
	if len(room.StrippedState) > 0 {
		if m := findOwnMembership(room.StrippedState, ownUserID); m != "" {
			return m
		}
		return event.MembershipInvite
	}
	if m := findOwnMembership(room.Timeline, ownUserID); m != "" {
		return m
	}
	if m := findOwnMembership(room.RequiredState, ownUserID); m != "" {
		return m
	}
	return event.MembershipJoin
}

func findOwnMembership(evts []*event.Event, ownUserID id.UserID) event.Membership {
	for _, evt := range slices.Backward(evts) {
		if evt.Type != event.StateMember || evt.GetStateKey() != ownUserID.String() {
			continue
		}
		var content struct {
			Membership event.Membership `json:"membership"`
		}
		if json.Unmarshal(evt.Content.VeryRaw, &content) == nil && content.Membership != "" {
			return content.Membership
		}
	}
	return ""
}
