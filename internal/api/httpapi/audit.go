// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"encoding/base64"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/amanuelmr/wickframe/internal/audit"
	"github.com/amanuelmr/wickframe/internal/notify"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
)

type userAgentKey struct{}

// record adds e to the audit log as done by the caller of the operation in
// ctx, unless e names its actor, from the caller's address and user agent. A
// failure is logged, not returned: what e records has already happened.
func (s Services) record(ctx context.Context, e audit.Entry) {
	if s.Audit == nil {
		return
	}
	if e.Actor == (id.ID{}) {
		e.Actor = actor(ctx).ID
	}
	e.IP, _ = ctx.Value(clientKey{}).(string)
	e.UserAgent, _ = ctx.Value(userAgentKey{}).(string)
	if err := s.Audit.Record(ctx, e); err != nil {
		s.Log.ErrorContext(ctx, "record an audit entry", "action", e.Action, logx.KeyErr, err)
	}
	if e.Action.Auth() && e.Outcome == audit.Success && s.SignInsChanged != nil {
		s.SignInsChanged()
	}
	if !e.Action.Auth() || s.Channels == nil {
		return
	}
	ev := &notify.AuthEvent{User: e.Actor.String(), Action: string(e.Action), Outcome: string(e.Outcome), IP: e.IP, Detail: e.Detail}
	if u, ok := strings.CutPrefix(e.Target, "user:"); ok {
		ev.User = u
	} else if e.Actor == (id.ID{}) {
		ev.User = ""
	}
	if err := s.Channels.Record(ctx, notify.Event{Type: notify.AuthPrefix + string(e.Action), Auth: ev}); err != nil {
		s.Log.ErrorContext(ctx, "record an auth event", "action", e.Action, logx.KeyErr, err)
	}
}

// secretNames lists the names of the secrets set, never their values.
func secretNames(secrets map[string]string) string {
	return strings.Join(slices.Sorted(maps.Keys(secrets)), ",")
}

type auditEntry struct {
	ID        string            `json:"id" format:"uuid"`
	At        time.Time         `json:"at"`
	Actor     string            `json:"actor,omitempty" format:"uuid" doc:"The user who acted; absent for none, such as a failed sign-in or a command run on the host."`
	Action    string            `json:"action" enum:"sign_in,sign_out,setup,password_change,password_reset,user_create,role_change,token_create,token_revoke,source_create,source_update,source_delete,channel_create,channel_update,channel_delete,candle_import,corporate_actions_import,reauth,passkey_add,passkey_remove,totp_enable,totp_disable,recovery_codes,oidc_link,oidc_unlink,share,unshare"`
	Target    string            `json:"target" doc:"What it was done to, such as user:<id>, token:<id>, source:<id> or channel:<id>."`
	IP        string            `json:"ip"`
	UserAgent string            `json:"userAgent"`
	Outcome   string            `json:"outcome" enum:"success,failure"`
	Detail    map[string]string `json:"detail" doc:"Never a secret: names, roles, scopes and the names of credentials set."`
}

type auditPage struct {
	Items         []auditEntry `json:"items" doc:"Newest first."`
	NextPageToken string       `json:"nextPageToken,omitempty" doc:"Absent on the last page."`
}

type auditInput struct {
	PageSize  int    `query:"pageSize" minimum:"1" maximum:"200" default:"50"`
	PageToken string `query:"pageToken" doc:"From the previous page's nextPageToken."`
}

func registerAudit(api huma.API, s Services) {
	huma.Register(api, huma.Operation{
		OperationID: "listAudit",
		Method:      http.MethodGet,
		Path:        "/api/v1/audit",
		Summary:     "Read the audit log",
		Description: "Returns the security audit log, newest first: sign-ins, signing out, setup, password and role changes, users added, " +
			"API tokens made and revoked, and data source changes. It is append-only, and never holds a secret.",
		Tags:     []string{"Audit"},
		Errors:   []int{http.StatusBadRequest},
		Metadata: allow(admin),
	}, func(ctx context.Context, in *auditInput) (*struct{ Body auditPage }, error) {
		var before id.ID
		if in.PageToken != "" {
			b, err := base64.RawURLEncoding.DecodeString(in.PageToken)
			if err != nil || len(b) != len(before) {
				return nil, huma.Error400BadRequest("pageToken is not one this API gave")
			}
			before = id.ID(b)
		}
		es, err := s.Audit.Entries(ctx, before, in.PageSize+1)
		if err != nil {
			s.Log.ErrorContext(ctx, "read the audit log", logx.KeyErr, err)
			return nil, huma.Error500InternalServerError("")
		}
		out := &struct{ Body auditPage }{}
		if len(es) > in.PageSize {
			es = es[:in.PageSize]
			out.Body.NextPageToken = base64.RawURLEncoding.EncodeToString(es[len(es)-1].ID[:])
		}
		out.Body.Items = make([]auditEntry, len(es))
		for i, e := range es {
			out.Body.Items[i] = auditEntry{
				ID: e.ID.String(), At: time.UnixMilli(e.At).UTC(), Action: string(e.Action), Target: e.Target,
				IP: e.IP, UserAgent: e.UserAgent, Outcome: string(e.Outcome), Detail: e.Detail,
			}
			if e.Actor != (id.ID{}) {
				out.Body.Items[i].Actor = e.Actor.String()
			}
		}
		return out, nil
	})
}
