package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// The statuses Silo understands.
const (
	statusQueued      = "queued"
	statusDownloading = "downloading"
	statusCompleted   = "completed"
	statusFailed      = "failed"
)

// A target's external id is "ask:<id>" for a HolyArrs request, or
// "title:<id>" when HolyArrs already had the title and made no request.
const (
	askPrefix   = "ask:"
	titlePrefix = "title:"
)

type router struct {
	pluginv1.UnimplementedRequestRouterServer
}

func (r *router) Fulfill(ctx context.Context, req *pluginv1.FulfillRequest) (*pluginv1.FulfillResponse, error) {
	desc := req.GetRequest()
	body, err := askFor(desc)
	if err != nil {
		return &pluginv1.FulfillResponse{Message: err.Error()}, nil
	}
	out := &pluginv1.FulfillResponse{}
	for _, q := range req.GetQualities() {
		conn := pickConnection(req.GetConnections(), q.GetIs4K())
		if conn == nil {
			out.Message = "no HolyArrs server is set up"
			continue
		}
		c, err := newClient(conn.GetBaseUrl(), conn.GetApiKey())
		if err != nil {
			return nil, err
		}
		body.FourK = q.GetIs4K()
		target, err := send(ctx, c, body, approvalNote(desc))
		if err != nil {
			var api *apiError
			if !errors.As(err, &api) || !api.permanent() {
				// Silo retries the whole submission later.
				return nil, err
			}
			target = &pluginv1.FulfillmentTarget{Status: statusFailed, Message: api.Message}
		}
		target.Quality = q.GetId()
		target.ConnectionId = conn.GetId()
		out.Targets = append(out.Targets, target)
	}
	return out, nil
}

// send files one request in HolyArrs and approves it, since Silo only calls
// the plugin for requests it has already approved. Sending the same request
// again finds the one made before.
func send(ctx context.Context, c *client, body askBody, note string) (*pluginv1.FulfillmentTarget, error) {
	a, err := c.makeAsk(ctx, body)
	if err != nil {
		var api *apiError
		// A 409 with "ready" means HolyArrs already has the title.
		if errors.As(err, &api) && api.Status == http.StatusConflict && api.Ready != nil {
			t := &pluginv1.FulfillmentTarget{
				ExternalId:     titlePrefix + strconv.FormatInt(api.TitleID, 10),
				ExternalStatus: "in_library",
				Status:         statusQueued,
				Message:        api.Message,
			}
			if *api.Ready {
				t.Status = statusCompleted
			}
			return t, nil
		}
		return nil, err
	}
	if a.State == "asked" {
		if a, err = c.approve(ctx, a.ID, note); err != nil {
			return nil, fmt.Errorf("approve the request in HolyArrs: %w", err)
		}
	}
	st := statusOf(a)
	return &pluginv1.FulfillmentTarget{
		ExternalId:     askPrefix + strconv.FormatInt(a.ID, 10),
		ExternalStatus: st.GetExternalStatus(),
		Status:         st.GetStatus(),
		Message:        st.GetMessage(),
	}, nil
}

func askFor(desc *pluginv1.RequestDescriptor) (askBody, error) {
	ids := desc.GetExternalIds()
	switch desc.GetMediaType() {
	case "movie":
		if ids["tmdb"] == "" {
			return askBody{}, errors.New("this movie has no TMDB id, which HolyArrs needs")
		}
		return askBody{Kind: "movie", ID: "tmdb:" + ids["tmdb"]}, nil
	case "series":
		for _, source := range []string{"tmdb", "tvdb", "imdb"} {
			if ids[source] != "" {
				return askBody{Kind: "show", ID: source + ":" + ids[source], Seasons: desc.GetSeasons()}, nil
			}
		}
		return askBody{}, errors.New("this series has no TMDB, TVDB or IMDb id")
	}
	return askBody{}, fmt.Errorf("HolyArrs requests do not cover %q", desc.GetMediaType())
}

func approvalNote(desc *pluginv1.RequestDescriptor) string {
	if name := strings.TrimSpace(desc.GetRequesterUsername()); name != "" {
		return "Requested in Silo by " + name
	}
	return "Requested in Silo"
}

// pickConnection chooses a server for a quality. With routing rules Silo
// passes only one; without them it passes every HolyArrs server.
func pickConnection(conns []*pluginv1.RouterConnection, is4K bool) *pluginv1.RouterConnection {
	if len(conns) == 0 {
		return nil
	}
	if is4K {
		for _, c := range conns {
			if c.GetConfig().GetFields()["supports_4k"].GetBoolValue() {
				return c
			}
		}
	}
	return conns[0]
}

// statusOf translates a HolyArrs request into a Silo target status.
func statusOf(a ask) *pluginv1.TargetStatus {
	st := &pluginv1.TargetStatus{Status: statusQueued, ExternalStatus: a.State}
	switch a.State {
	case "available":
		st.Status = statusCompleted
	case "turned_down":
		st.Status = statusFailed
		st.Message = "Turned down in HolyArrs"
		if a.Note != "" {
			st.Message += ": " + a.Note
		}
	case "approved":
		switch {
		case a.Problem != "":
			st.Status = statusFailed
			st.Message = a.Problem
		case a.TitleID == nil && !a.Adding:
			st.Status = statusFailed
			st.Message = "HolyArrs approved the request but could not add the title"
		default:
			if a.Step != nil {
				st.ExternalStatus = a.Step.Kind
				if a.Step.Kind == "downloading" || a.Step.Kind == "importing" {
					st.Status = statusDownloading
				}
			}
			if a.Down != nil && a.Down.Downloads > 0 {
				st.Status = statusDownloading
				st.Progress = progressOf(a.Down)
			}
		}
	}
	return st
}

// phases translates HolyArrs download phases into the ones Silo shows.
var phases = map[string]string{
	"waiting":           "queued",
	"downloading":       "downloading",
	"stalled":           "stalled",
	"paused":            "paused",
	"waiting_to_import": "importing",
	"importing":         "importing",
	"needs_a_decision":  "import_blocked",
	"import_refused":    "import_blocked",
}

func progressOf(d *download) *pluginv1.DownloadProgress {
	p := &pluginv1.DownloadProgress{Phase: phases[d.Phase], Downloads: d.Downloads}
	if p.Phase == "" {
		p.Phase = "downloading"
	}
	if d.Size > 0 && d.SizeLeft != nil {
		p.BytesTotal, p.BytesLeft = d.Size, *d.SizeLeft
	}
	if d.ETA != nil && *d.ETA >= 0 {
		p.EstimatedCompletion = timestamppb.New(time.Now().Add(time.Duration(*d.ETA) * time.Second))
	}
	return p
}

func (r *router) CheckStatus(ctx context.Context, req *pluginv1.CheckStatusRequest) (*pluginv1.CheckStatusResponse, error) {
	conns := map[string]*pluginv1.RouterConnection{}
	for _, c := range req.GetConnections() {
		conns[c.GetId()] = c
	}
	out := &pluginv1.CheckStatusResponse{}
	var firstErr error
	for _, t := range req.GetTargets() {
		// A "title:" target has no request to ask about; Silo completes it
		// when the title shows up in its library.
		id, err := strconv.ParseInt(strings.TrimPrefix(t.GetExternalId(), askPrefix), 10, 64)
		conn := conns[t.GetConnectionId()]
		if !strings.HasPrefix(t.GetExternalId(), askPrefix) || err != nil || conn == nil {
			continue
		}
		st, err := askStatus(ctx, conn, id)
		if err != nil {
			// Leave this target as it is and try again on the next pass.
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		st.Quality = t.GetQuality()
		st.ConnectionId = t.GetConnectionId()
		out.Statuses = append(out.Statuses, st)
	}
	if len(out.Statuses) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return out, nil
}

func askStatus(ctx context.Context, conn *pluginv1.RouterConnection, id int64) (*pluginv1.TargetStatus, error) {
	c, err := newClient(conn.GetBaseUrl(), conn.GetApiKey())
	if err != nil {
		return nil, err
	}
	a, err := c.getAsk(ctx, id)
	if err != nil {
		var api *apiError
		// Only HolyArrs's own "no such ask" means it was removed; any other
		// 404 is more likely a wrong address.
		if errors.As(err, &api) && api.Status == http.StatusNotFound && api.Message == "no such ask" {
			return &pluginv1.TargetStatus{Status: statusFailed, ExternalStatus: "removed", Message: "The request was removed in HolyArrs"}, nil
		}
		return nil, err
	}
	return statusOf(a), nil
}

func (r *router) TestConnection(ctx context.Context, req *pluginv1.TestConnectionRequest) (*pluginv1.TestConnectionResponse, error) {
	c, err := newClient(req.GetConnection().GetBaseUrl(), req.GetConnection().GetApiKey())
	if err == nil {
		err = c.check(ctx)
	}
	if err != nil {
		return &pluginv1.TestConnectionResponse{Message: err.Error()}, nil
	}
	return &pluginv1.TestConnectionResponse{Ok: true, Message: "Connected to HolyArrs"}, nil
}

func (r *router) ListConfigOptions(context.Context, *pluginv1.ListConfigOptionsRequest) (*pluginv1.ListConfigOptionsResponse, error) {
	return &pluginv1.ListConfigOptionsResponse{}, nil
}

func (r *router) Validate(context.Context, *pluginv1.ValidateRequest) (*pluginv1.ValidateResponse, error) {
	return &pluginv1.ValidateResponse{}, nil
}
