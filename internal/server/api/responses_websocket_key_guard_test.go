// 职责: 验证 Responses WebSocket 每个请求都重新校验 API Key，失效后下一个请求即被拒并映射为 401/403。
// 关联文件:
//   internal/server/api/responses_websocket_key_guard.go
//   internal/server/biz/auth.go
// 遵循的 Rules:
//   .agents/rules/go-general.md

package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/server/biz"
	"github.com/looplj/axonhub/internal/server/orchestrator"
	"github.com/looplj/axonhub/llm/httpclient"
)

type fakeKeyAuth struct {
	err   error
	calls int
}

func (f *fakeKeyAuth) AuthenticateAPIKey(context.Context, string) (*ent.APIKey, error) {
	f.calls++
	return nil, f.err
}

func TestGuardAPIKeyActive_RechecksEveryRequest(t *testing.T) {
	auth := &fakeKeyAuth{}
	processed := 0
	guarded := guardAPIKeyActive(auth, func(context.Context, *httpclient.Request) (orchestrator.ChatCompletionResult, error) {
		processed++
		return orchestrator.ChatCompletionResult{}, nil
	})

	ctx := contexts.WithAPIKey(context.Background(), &ent.APIKey{Key: "ah-key"})

	_, err := guarded(ctx, &httpclient.Request{})
	require.NoError(t, err)
	require.Equal(t, 1, processed)

	// The employee is deactivated while the socket stays open.
	auth.err = fmt.Errorf("api key creator not activated: %w", biz.ErrInvalidAPIKey)

	_, err = guarded(ctx, &httpclient.Request{})
	require.ErrorIs(t, err, errSessionAPIKeyRejected)
	require.ErrorIs(t, err, biz.ErrInvalidAPIKey)
	require.Equal(t, 1, processed, "a rejected key must not reach the model")
	require.Equal(t, 2, auth.calls)

	_, err = guarded(context.Background(), &httpclient.Request{})
	require.NoError(t, err, "requests without an API key are not re-authenticated")
	require.Equal(t, 2, processed)
}

func TestGuardAPIKeyActive_NilAuthenticatorPassesThrough(t *testing.T) {
	process := func(context.Context, *httpclient.Request) (orchestrator.ChatCompletionResult, error) {
		return orchestrator.ChatCompletionResult{}, nil
	}

	guarded := guardAPIKeyActive(authenticatorOrNil(nil), process)
	_, err := guarded(contexts.WithAPIKey(context.Background(), &ent.APIKey{Key: "ah-key"}), &httpclient.Request{})
	require.NoError(t, err)
}

func TestSessionAPIKeyWebSocketError_Status(t *testing.T) {
	reject := func(err error) error { return fmt.Errorf("%w: %w", errSessionAPIKeyRejected, err) }

	cases := []struct {
		err    error
		status int
		code   string
	}{
		{reject(biz.ErrInvalidAPIKey), http.StatusUnauthorized, "invalid_api_key"},
		{reject(&ent.NotFoundError{}), http.StatusUnauthorized, "invalid_api_key"},
		{reject(biz.ErrMemberSuspended), http.StatusForbidden, "member_suspended"},
		{reject(biz.ErrCompanySuspended), http.StatusForbidden, "company_suspended"},
		{reject(errors.New("db down")), http.StatusInternalServerError, "api_key_validation_failed"},
	}

	for _, tc := range cases {
		httpErr := sessionAPIKeyWebSocketError(context.Background(), tc.err)
		require.NotNil(t, httpErr, tc.code)
		require.Equal(t, tc.status, httpErr.StatusCode, tc.code)
		require.Contains(t, string(httpErr.Body), tc.code)
	}

	require.Nil(t, sessionAPIKeyWebSocketError(context.Background(), biz.ErrInvalidAPIKey), "only session rejections are mapped")
}
