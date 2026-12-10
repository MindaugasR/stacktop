package redis

import (
	"context"
	"time"

	"github.com/MindaugasR/stacktop/internal/resp"
)

// The RESP client lives in internal/resp (the laravel module uses it too).
type (
	conn        = resp.Conn
	serverError = resp.ServerError
)

func dial(ctx context.Context, addr string, useTLS bool, timeout time.Duration) (*conn, error) {
	return resp.Dial(ctx, addr, useTLS, timeout)
}

func asString(v any) string { return resp.AsString(v) }
func asInt(v any) int64     { return resp.AsInt(v) }
