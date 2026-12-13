// Package slidingsync implements the client side of MSC4186 (Simplified Sliding Sync).
package slidingsync

import (
	"encoding/json"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

type Request struct {
	ConnID            string                   `json:"conn_id,omitzero"`
	Pos               string                   `json:"pos,omitzero"`
	Timeout           int                      `json:"timeout,omitzero"`
	SetPresence       event.Presence           `json:"set_presence,omitzero"`
	Lists             map[string]ListConfig    `json:"lists,omitzero"`
	RoomSubscriptions map[id.RoomID]RoomConfig `json:"room_subscriptions,omitzero"`
	Extensions        *ExtensionsRequest       `json:"extensions,omitzero"`
}

type RoomConfig struct {
	TimelineLimit int           `json:"timeline_limit"`
	RequiredState RequiredState `json:"required_state"`
}

type ListConfig struct {
	RoomConfig
	Range   *[2]int     `json:"range,omitzero"`
	Filters *RoomFilter `json:"filters,omitzero"`
}

type RequiredState struct {
	Include     []StateMatcher `json:"include,omitzero"`
	Exclude     []StateMatcher `json:"exclude,omitzero"`
	LazyMembers bool           `json:"lazy_members,omitzero"`
}

// StateMatcher matches state events; a nil field matches any value.
type StateMatcher struct {
	Type     *string `json:"type,omitzero"`
	StateKey *string `json:"state_key,omitzero"`
}

type RoomFilter struct {
	IsDM         *bool             `json:"is_dm,omitzero"`
	Spaces       []id.RoomID       `json:"spaces,omitzero"`
	IsEncrypted  *bool             `json:"is_encrypted,omitzero"`
	IsInvited    *bool             `json:"is_invited,omitzero"`
	RoomTypes    []*event.RoomType `json:"room_types,omitzero"`
	NotRoomTypes []*event.RoomType `json:"not_room_types,omitzero"`
	Tags         []event.RoomTag   `json:"tags,omitzero"`
	NotTags      []event.RoomTag   `json:"not_tags,omitzero"`
}

type Response struct {
	Pos        string                    `json:"pos"`
	Lists      map[string]ListResult     `json:"lists,omitzero"`
	Rooms      map[id.RoomID]*RoomResult `json:"rooms,omitzero"`
	Extensions ExtensionsResponse        `json:"extensions"`
}

type ListResult struct {
	Count int `json:"count"`
}

// RoomResult is a delta unless Initial is set; see MSC4186 "RoomResult".
type RoomResult struct {
	BumpStamp        *int64                        `json:"bump_stamp,omitzero"`
	Membership       event.Membership              `json:"membership,omitzero"`
	Lists            []string                      `json:"lists,omitzero"`
	Name             Nullable[string]              `json:"name"`
	Avatar           Nullable[id.ContentURIString] `json:"avatar"`
	Heroes           []Hero                        `json:"heroes,omitzero"`
	IsDM             *bool                         `json:"is_dm,omitzero"`
	Initial          bool                          `json:"initial,omitzero"`
	ExpandedTimeline bool                          `json:"expanded_timeline,omitzero"`
	RequiredState    []*event.Event                `json:"required_state,omitzero"`
	Timeline         []*event.Event                `json:"timeline,omitzero"`
	PrevBatch        string                        `json:"prev_batch,omitzero"`
	Limited          bool                          `json:"limited,omitzero"`
	NumLive          *int                          `json:"num_live,omitzero"`
	JoinedCount      *int                          `json:"joined_count,omitzero"`
	InvitedCount     *int                          `json:"invited_count,omitzero"`
	StrippedState    []*event.Event                `json:"stripped_state,omitzero"`
}

type Hero struct {
	UserID      id.UserID           `json:"user_id"`
	DisplayName string              `json:"displayname,omitzero"`
	AvatarURL   id.ContentURIString `json:"avatar_url,omitzero"`
}

// IsStateStub reports whether a required_state entry marks deleted state.
func IsStateStub(evt *event.Event) bool {
	return len(evt.Content.VeryRaw) == 0
}

// Nullable distinguishes an omitted field (Set false) from an explicit null (Set true, Value nil).
type Nullable[T any] struct {
	Set   bool
	Value *T
}

func (n *Nullable[T]) UnmarshalJSON(data []byte) error {
	n.Set = true
	return json.Unmarshal(data, &n.Value)
}

func (n Nullable[T]) MarshalJSON() ([]byte, error) {
	return json.Marshal(n.Value)
}

// Extension shapes follow MSC3884 (e2ee), MSC3885 (to_device), MSC3959 (account_data),
// MSC3960 (receipts) and MSC3961 (typing).
type ExtensionsRequest struct {
	ToDevice    *ToDeviceRequest `json:"to_device,omitzero"`
	E2EE        *ExtensionToggle `json:"e2ee,omitzero"`
	AccountData *ExtensionToggle `json:"account_data,omitzero"`
	Receipts    *ExtensionToggle `json:"receipts,omitzero"`
	Typing      *ExtensionToggle `json:"typing,omitzero"`
}

type ExtensionToggle struct {
	Enabled bool `json:"enabled"`
}

type ToDeviceRequest struct {
	Enabled bool   `json:"enabled"`
	Since   string `json:"since,omitzero"`
	Limit   int    `json:"limit,omitzero"`
}

type ExtensionsResponse struct {
	ToDevice    *ToDeviceResponse    `json:"to_device,omitzero"`
	E2EE        *E2EEResponse        `json:"e2ee,omitzero"`
	AccountData *AccountDataResponse `json:"account_data,omitzero"`
	Receipts    *RoomEventsResponse  `json:"receipts,omitzero"`
	Typing      *RoomEventsResponse  `json:"typing,omitzero"`
}

type ToDeviceResponse struct {
	NextBatch string         `json:"next_batch"`
	Events    []*event.Event `json:"events,omitzero"`
}

type E2EEResponse struct {
	DeviceLists                  mautrix.DeviceLists `json:"device_lists"`
	DeviceOTKCount               mautrix.OTKCount    `json:"device_one_time_keys_count"`
	DeviceUnusedFallbackKeyTypes []id.KeyAlgorithm   `json:"device_unused_fallback_key_types,omitzero"`
}

type AccountDataResponse struct {
	Global []*event.Event               `json:"global,omitzero"`
	Rooms  map[id.RoomID][]*event.Event `json:"rooms,omitzero"`
}

type RoomEventsResponse struct {
	Rooms map[id.RoomID]*event.Event `json:"rooms,omitzero"`
}
