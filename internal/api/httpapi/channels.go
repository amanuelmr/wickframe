// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/amanuelmr/wickframe/internal/audit"
	"github.com/amanuelmr/wickframe/internal/identity"
	"github.com/amanuelmr/wickframe/internal/notify"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
)

type channelSetting struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Secret   bool   `json:"secret" doc:"Set in secrets, write-only."`
	Required bool   `json:"required"`
}

type channelKind struct {
	Kind     string           `json:"kind" enum:"webhook,email,telegram,discord,ntfy"`
	Settings []channelSetting `json:"settings"`
}

type channel struct {
	ID       string            `json:"id" format:"uuid"`
	Kind     string            `json:"kind" enum:"webhook,email,telegram,discord,ntfy"`
	Name     string            `json:"name"`
	Settings map[string]string `json:"settings" doc:"The settings that are not secret."`
	Secrets  []string          `json:"secrets" doc:"The names of the secret settings that are set; their values are never returned."`
	Enabled  bool              `json:"enabled"`
	Problem  string            `json:"problem,omitempty" doc:"Why the last delivery failed for good, such as a 404 from the receiver, until one succeeds."`
	// SigningSecret is shown once, when Wickframe made it.
	SigningSecret string    `json:"signingSecret,omitempty" doc:"A webhook's signing secret, returned only by the request that made it."`
	Version       int32     `json:"version" doc:"The stored version, also sent as the ETag."`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

type channelOutput struct {
	ETag string `header:"ETag"`
	Body channel
}

type channelIDInput struct {
	ID string `path:"id" format:"uuid"`
}

type createChannelInput struct {
	Body struct {
		Kind     string            `json:"kind" enum:"webhook,email,telegram,discord,ntfy"`
		Name     string            `json:"name" minLength:"1" maxLength:"100"`
		Settings map[string]string `json:"settings,omitempty"`
		Secrets  map[string]string `json:"secrets,omitempty" doc:"The secret settings, write-only. A webhook without a signingSecret gets one, returned once."`
		Enabled  *bool             `json:"enabled,omitempty" doc:"True when absent."`
	}
}

type patchChannelInput struct {
	ID      string `path:"id" format:"uuid"`
	IfMatch string `header:"If-Match" doc:"The ETag of the version the change was made to; required."`
	Body    struct {
		Name     *string           `json:"name,omitempty" minLength:"1" maxLength:"100"`
		Settings map[string]string `json:"settings,omitempty" doc:"Replaces the settings as a whole."`
		Secrets  map[string]string `json:"secrets,omitempty" doc:"The secret settings to set, write-only: one left out keeps its value, and one set to \"\" is removed."`
		Enabled  *bool             `json:"enabled,omitempty"`
	} `contentType:"application/merge-patch+json"`
}

type channelTest struct {
	OK     bool   `json:"ok"`
	Status int    `json:"status,omitempty" doc:"The receiver's HTTP status, when it answered."`
	Error  string `json:"error,omitempty"`
}

type attempt struct {
	At         time.Time `json:"at"`
	DurationMS int32     `json:"durationMs"`
	Result     string    `json:"result" enum:"ok,retry,failed"`
	HTTPStatus int32     `json:"httpStatus,omitempty"`
	Error      string    `json:"error,omitempty"`
}

type delivery struct {
	ID          string     `json:"id" format:"uuid"`
	Event       string     `json:"event" format:"uuid"`
	Type        string     `json:"type" doc:"alert.fired, or the app's own event: source.down or source.up."`
	Alert       string     `json:"alert,omitempty" format:"uuid" doc:"Absent for the app's own events."`
	AlertName   string     `json:"alertName,omitempty"`
	Channel     string     `json:"channel" format:"uuid"`
	ChannelName string     `json:"channelName,omitempty" doc:"Absent when the channel was deleted."`
	Kind        string     `json:"kind,omitempty"`
	Status      string     `json:"status" enum:"pending,delivered,failed"`
	Attempts    int32      `json:"attempts"`
	NextAt      *time.Time `json:"nextAt,omitempty" doc:"When a pending delivery is tried next."`
	LastError   string     `json:"lastError,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`
	History     []attempt  `json:"history,omitempty" doc:"Every attempt, oldest first; only on a single delivery."`
}

type deliveryPage struct {
	Items         []delivery `json:"items" doc:"Newest first."`
	NextPageToken string     `json:"nextPageToken,omitempty" doc:"Absent on the last page."`
}

func toChannel(s Services, c notify.Channel) channel {
	settings := c.Settings
	if settings == nil {
		settings = map[string]string{}
	}
	return channel{
		ID: c.ID.String(), Kind: string(c.Kind), Name: c.Name, Settings: settings, Secrets: s.Channels.SecretNames(c),
		Enabled: c.Enabled, Problem: c.Problem, Version: c.Version,
		CreatedAt: time.UnixMilli(c.CreatedAt).UTC(), UpdatedAt: time.UnixMilli(c.UpdatedAt).UTC(),
	}
}

func toDelivery(d notify.DeliveryView) delivery {
	out := delivery{
		ID: d.ID.String(), Event: d.Event.String(), Type: d.Type, AlertName: d.AlertName, Channel: d.Channel.String(),
		ChannelName: d.ChannelName, Kind: string(d.Kind), Status: string(d.Status), Attempts: d.Attempts, LastError: d.LastError,
		CreatedAt: time.UnixMilli(d.CreatedAt).UTC(), UpdatedAt: time.UnixMilli(d.UpdatedAt).UTC(),
	}
	if d.Alert != (id.ID{}) {
		out.Alert = d.Alert.String()
	}
	if d.Status == notify.Pending {
		at := time.UnixMilli(d.NextAt).UTC()
		out.NextAt = &at
	}
	return out
}

// mayChangeEvents refuses a member's change to the app's events a webhook
// sends, since source events are about the whole install (09-api §10).
func mayChangeEvents(ctx context.Context, cur, next string) error {
	if next != cur && actor(ctx).Role != identity.RoleAdmin {
		return huma.Error403Forbidden("only an admin may subscribe a channel to the app's events")
	}
	return nil
}

// notifyError maps the channel service's errors to problems.
func notifyError(ctx context.Context, s Services, err error, what string) error {
	var v *notify.ValidationError
	switch {
	case errors.As(err, &v):
		return invalidField(v.Field, v.Message, nil)
	case errors.Is(err, notify.ErrNotFound):
		return huma.Error404NotFound("no such " + what)
	case errors.Is(err, notify.ErrVersionMismatch):
		return huma.Error412PreconditionFailed("the " + what + " changed elsewhere")
	default:
		s.Log.ErrorContext(ctx, what, logx.KeyErr, err)
		return huma.Error500InternalServerError("")
	}
}

func registerChannels(api huma.API, s Services) {
	scope := allowScope(member, identity.ScopeAlerts)
	tags := []string{"Notifications"}
	parse := func(raw, what string) (id.ID, error) {
		v, err := id.Parse(raw)
		if err != nil {
			return v, huma.Error404NotFound("no such " + what)
		}
		return v, nil
	}
	respond := func(ctx context.Context, c notify.Channel, err error) (*channelOutput, error) {
		if err != nil {
			return nil, notifyError(ctx, s, err, "channel")
		}
		return &channelOutput{ETag: etag(c.Version), Body: toChannel(s, c)}, nil
	}
	huma.Register(api, huma.Operation{
		OperationID: "listChannelKinds", Method: http.MethodGet, Path: "/api/v1/notification-channel-kinds",
		Summary: "Channel kinds", Description: "The kinds of notification channel, with their settings.", Tags: tags, Metadata: scope,
	}, func(context.Context, *struct{}) (*struct {
		Body struct {
			Items []channelKind `json:"items" doc:"By kind."`
		}
	}, error,
	) {
		out := &struct {
			Body struct {
				Items []channelKind `json:"items" doc:"By kind."`
			}
		}{}
		for _, n := range s.Channels.Kinds() {
			k := channelKind{Kind: string(n.Kind())}
			for _, st := range n.Settings() {
				k.Settings = append(k.Settings, channelSetting(st))
			}
			out.Body.Items = append(out.Body.Items, k)
		}
		return out, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "listChannels", Method: http.MethodGet, Path: "/api/v1/notification-channels",
		Summary: "List your notification channels", Tags: tags, Metadata: scope,
	}, func(ctx context.Context, _ *struct{}) (*struct {
		Body struct {
			Items []channel `json:"items" doc:"Oldest first."`
		}
	}, error,
	) {
		cs, err := s.Channels.List(ctx, owner(ctx))
		if err != nil {
			return nil, notifyError(ctx, s, err, "channel")
		}
		out := &struct {
			Body struct {
				Items []channel `json:"items" doc:"Oldest first."`
			}
		}{}
		out.Body.Items = make([]channel, 0, len(cs))
		for _, c := range cs {
			out.Body.Items = append(out.Body.Items, toChannel(s, c))
		}
		return out, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "createChannel", Method: http.MethodPost, Path: "/api/v1/notification-channels",
		Summary: "Add a notification channel", Tags: tags, DefaultStatus: http.StatusCreated,
		Errors: []int{http.StatusUnprocessableEntity}, Metadata: scope,
	}, func(ctx context.Context, in *createChannelInput) (*channelOutput, error) {
		if err := mayChangeEvents(ctx, "", in.Body.Settings["events"]); err != nil {
			return nil, err
		}
		enabled := in.Body.Enabled == nil || *in.Body.Enabled
		c, shown, err := s.Channels.Create(ctx, owner(ctx), notify.ChannelInput{
			Kind: notify.Kind(in.Body.Kind), Name: in.Body.Name, Settings: in.Body.Settings, Secrets: in.Body.Secrets, Enabled: enabled,
		})
		if err == nil {
			s.record(ctx, audit.Entry{
				Action: audit.ChannelCreate, Target: "channel:" + c.ID.String(), Outcome: audit.Success,
				Detail: map[string]string{"kind": string(c.Kind), "secrets": secretNames(in.Body.Secrets)},
			})
		}
		out, err := respond(ctx, c, err)
		if out != nil {
			out.Body.SigningSecret = shown
		}
		return out, err
	})
	huma.Register(api, huma.Operation{
		OperationID: "getChannel", Method: http.MethodGet, Path: "/api/v1/notification-channels/{id}",
		Summary: "A notification channel", Tags: tags, Errors: []int{http.StatusNotFound}, Metadata: scope,
	}, func(ctx context.Context, in *channelIDInput) (*channelOutput, error) {
		cid, err := parse(in.ID, "channel")
		if err != nil {
			return nil, err
		}
		c, err := s.Channels.Get(ctx, owner(ctx), cid)
		return respond(ctx, c, err)
	})
	huma.Register(api, huma.Operation{
		OperationID: "updateChannel", Method: http.MethodPatch, Path: "/api/v1/notification-channels/{id}",
		Summary: "Change a notification channel", Tags: tags,
		Errors:   []int{http.StatusNotFound, http.StatusPreconditionFailed, http.StatusPreconditionRequired, http.StatusUnprocessableEntity},
		Metadata: scope,
	}, func(ctx context.Context, in *patchChannelInput) (*channelOutput, error) {
		expected, err := ifMatchVersion(in.IfMatch)
		if err != nil {
			return nil, err
		}
		cid, err := parse(in.ID, "channel")
		if err != nil {
			return nil, err
		}
		cur, err := s.Channels.Get(ctx, owner(ctx), cid)
		if err != nil {
			return respond(ctx, cur, err)
		}
		up := notify.ChannelInput{Kind: cur.Kind, Name: cur.Name, Settings: cur.Settings, Secrets: in.Body.Secrets, Enabled: cur.Enabled}
		if in.Body.Settings != nil {
			if err := mayChangeEvents(ctx, cur.Settings["events"], in.Body.Settings["events"]); err != nil {
				return nil, err
			}
			up.Settings = in.Body.Settings
		}
		if in.Body.Name != nil {
			up.Name = *in.Body.Name
		}
		if in.Body.Enabled != nil {
			up.Enabled = *in.Body.Enabled
		}
		c, err := s.Channels.Update(ctx, owner(ctx), cid, expected, up)
		if err == nil {
			s.record(ctx, audit.Entry{
				Action: audit.ChannelUpdate, Target: "channel:" + c.ID.String(), Outcome: audit.Success,
				Detail: map[string]string{"kind": string(c.Kind), "secrets": secretNames(in.Body.Secrets)},
			})
		}
		return respond(ctx, c, err)
	})
	huma.Register(api, huma.Operation{
		OperationID: "deleteChannel", Method: http.MethodDelete, Path: "/api/v1/notification-channels/{id}",
		Summary: "Delete a notification channel", Description: "Its alerts no longer notify it; its deliveries keep their history.",
		Tags: tags, DefaultStatus: http.StatusNoContent, Errors: []int{http.StatusNotFound}, Metadata: scope,
	}, func(ctx context.Context, in *channelIDInput) (*struct{}, error) {
		cid, err := parse(in.ID, "channel")
		if err != nil {
			return nil, err
		}
		if err := s.Channels.Delete(ctx, owner(ctx), cid); err != nil {
			return nil, notifyError(ctx, s, err, "channel")
		}
		s.record(ctx, audit.Entry{Action: audit.ChannelDelete, Target: "channel:" + cid.String(), Outcome: audit.Success})
		return &struct{}{}, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "testChannel", Method: http.MethodPost, Path: "/api/v1/notification-channels/{id}:test",
		Summary: "Send a test notification", Description: "Sends a test message now, once, and says how the receiver answered.",
		Tags: tags, Errors: []int{http.StatusNotFound}, Metadata: scope,
	}, func(ctx context.Context, in *channelIDInput) (*struct{ Body channelTest }, error) {
		cid, err := parse(in.ID, "channel")
		if err != nil {
			return nil, err
		}
		r, err := s.Channels.Test(ctx, owner(ctx), cid)
		if err != nil {
			return nil, notifyError(ctx, s, err, "channel")
		}
		out := &struct{ Body channelTest }{channelTest{OK: r.Err == nil, Status: r.Status}}
		if r.Err != nil {
			out.Body.Error = r.Err.Error()
		}
		return out, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "listDeliveries", Method: http.MethodGet, Path: "/api/v1/notification-deliveries",
		Summary: "Your notifications' deliveries", Description: "Deliveries of your alerts' firings to your channels, newest first.",
		Tags: tags, Errors: []int{http.StatusBadRequest}, Metadata: scope,
	}, func(ctx context.Context, in *struct {
		Status string `query:"status" enum:"pending,delivered,failed" doc:"Only deliveries in this status; all when absent."`
		Alert  string `query:"alert" format:"uuid" doc:"Only this alert's deliveries; all when absent."`
		PageInput
	},
	) (*struct{ Body deliveryPage }, error) {
		before, err := pageCursor(in.PageToken)
		if err != nil {
			return nil, err
		}
		var alert id.ID
		if in.Alert != "" {
			if alert, err = id.Parse(in.Alert); err != nil {
				return nil, invalidField("query.alert", "must be a UUID", in.Alert)
			}
		}
		ds, err := s.Channels.Deliveries(ctx, owner(ctx), notify.Status(in.Status), alert, before, in.PageSize+1)
		if err != nil {
			return nil, notifyError(ctx, s, err, "delivery")
		}
		out := &struct{ Body deliveryPage }{deliveryPage{Items: make([]delivery, 0, min(len(ds), in.PageSize))}}
		for i, d := range ds {
			if i == in.PageSize {
				out.Body.NextPageToken = pageToken(ds[i-1].ID)
				break
			}
			out.Body.Items = append(out.Body.Items, toDelivery(d))
		}
		return out, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "getDelivery", Method: http.MethodGet, Path: "/api/v1/notification-deliveries/{id}",
		Summary: "A delivery with its attempts", Tags: tags, Errors: []int{http.StatusNotFound}, Metadata: scope,
	}, func(ctx context.Context, in *channelIDInput) (*struct{ Body delivery }, error) {
		did, err := parse(in.ID, "delivery")
		if err != nil {
			return nil, err
		}
		d, as, err := s.Channels.Delivery(ctx, owner(ctx), did)
		if err != nil {
			return nil, notifyError(ctx, s, err, "delivery")
		}
		out := &struct{ Body delivery }{toDelivery(d)}
		out.Body.History = make([]attempt, 0, len(as))
		for _, a := range as {
			out.Body.History = append(out.Body.History, attempt{
				At: time.UnixMilli(a.At).UTC(), DurationMS: a.DurationMS, Result: string(a.Result), HTTPStatus: a.HTTPStatus, Error: a.Error,
			})
		}
		return out, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "retryDelivery", Method: http.MethodPost, Path: "/api/v1/notification-deliveries/{id}:retry",
		Summary: "Retry a failed delivery now", Description: "Sends it again with the same webhook-id, so a receiver that had it can drop it. Only a failed delivery can be retried.",
		Tags: tags, DefaultStatus: http.StatusNoContent, Errors: []int{http.StatusNotFound}, Metadata: scope,
	}, func(ctx context.Context, in *channelIDInput) (*struct{}, error) {
		did, err := parse(in.ID, "delivery")
		if err != nil {
			return nil, err
		}
		if err := s.Channels.Retry(ctx, owner(ctx), did); err != nil {
			return nil, notifyError(ctx, s, err, "failed delivery")
		}
		return &struct{}{}, nil
	})
}
