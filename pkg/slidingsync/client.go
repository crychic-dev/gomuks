package slidingsync

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"maunium.net/go/mautrix"
)

// MUnknownPos means the server expired the connection; restart it without a pos.
var MUnknownPos = mautrix.RespError{ErrCode: "M_UNKNOWN_POS", StatusCode: http.StatusBadRequest}

// UnstableFeature is the /versions flag of the unstable endpoint.
const UnstableFeature = "org.matrix.simplified_msc3575"

// Feature reports server support for the unstable endpoint.
var Feature = mautrix.UnstableFeature{UnstableFlag: UnstableFeature}

func IsUnknownPos(err error) bool {
	return errors.Is(err, MUnknownPos)
}

// Conn sends sync requests, preferring the stable /v4/sync endpoint and falling
// back to the unstable one once the server reports v4 as unimplemented.
type Conn struct {
	Client *mautrix.Client
	// LazyWildcardState stands in for "all state with lazy members" on the
	// unstable endpoint, which drops lazy loading whenever all state is requested.
	LazyWildcardState []StateMatcher

	unstable bool
}

func (c *Conn) Sync(ctx context.Context, req *Request) (*Response, error) {
	if !c.unstable {
		resp, err := c.syncStable(ctx, req)
		if !isUnimplemented(err) {
			return resp, err
		}
		c.unstable = true
		c.Client.Log.Info().Err(err).Msg("Server has no /v4/sync, using the unstable sliding sync endpoint")
	}
	return c.syncUnstable(ctx, req)
}

// isUnimplemented matches M_UNRECOGNIZED and bare 404s from proxies or older servers.
func isUnimplemented(err error) bool {
	var httpErr mautrix.HTTPError
	return errors.Is(err, mautrix.MUnrecognized) ||
		(errors.As(err, &httpErr) && httpErr.IsStatus(http.StatusNotFound) && httpErr.RespError == nil)
}

func (c *Conn) syncStable(ctx context.Context, req *Request) (*Response, error) {
	var resp Response
	_, err := c.Client.MakeFullRequest(ctx, mautrix.FullRequest{
		Method:       http.MethodPost,
		URL:          c.Client.BuildClientURL("v4", "sync"),
		RequestJSON:  req,
		ResponseJSON: &resp,
	})
	if err != nil {
		return nil, err
	}
	return &resp, nil
}

func (c *Conn) syncUnstable(ctx context.Context, req *Request) (*Response, error) {
	body, err := toUnstableRequest(req, c.LazyWildcardState)
	if err != nil {
		return nil, err
	}
	query := make(map[string]string)
	if req.Pos != "" {
		query["pos"] = req.Pos
	}
	if req.Timeout > 0 {
		query["timeout"] = strconv.Itoa(req.Timeout)
	}
	if req.SetPresence != "" {
		query["set_presence"] = string(req.SetPresence)
	}
	path := mautrix.ClientURLPath{"unstable", UnstableFeature, "sync"}
	data, err := c.Client.MakeFullRequest(ctx, mautrix.FullRequest{
		Method:      http.MethodPost,
		URL:         c.Client.BuildURLWithQuery(path, query),
		RequestJSON: body,
	})
	if err != nil {
		return nil, err
	}
	var resp Response
	if err = json.Unmarshal(data, &resp); err != nil {
		return nil, err
	}
	if err = normalizeUnstableResponse(data, &resp, c.Client.UserID); err != nil {
		return nil, err
	}
	return &resp, nil
}
