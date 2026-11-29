package middleware

import (
	"context"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"
)

const clientRequestIDHeader = "X-Client-Request-ID"

// ClientRequestID ensures every request has a unique client_request_id in request.Context().
//
// This is used by the Ops monitoring module for end-to-end request correlation.
func ClientRequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request == nil {
			c.Next()
			return
		}

		if v, _ := c.Request.Context().Value(ctxkey.ClientRequestID).(string); strings.TrimSpace(v) != "" {
			var valid bool
			v, valid = normalizeCorrelationID(v)
			if !valid {
				v = uuid.New().String()
			}
			c.Header(clientRequestIDHeader, v)
			ctx := context.WithValue(c.Request.Context(), ctxkey.ClientRequestID, v)
			c.Request = c.Request.WithContext(ctx)
			c.Next()
			return
		}

		// Caller-supplied correlation id. A metered caller (the platform's agent
		// runner) passes the task/turn lineage through this header so the usage
		// row can be tied back to the exact turn that spent it — without it the
		// only correlation left is the timestamp, which cannot separate one
		// tenant's call from another's in the same second.
		//
		// Bounded by the same rule as every other persistent correlation id, and
		// an unusable value falls back to a generated UUID rather than failing
		// the request: a malformed correlation header must never deny service.
		if inbound, ok := normalizeCorrelationID(c.GetHeader(clientRequestIDHeader)); ok {
			c.Header(clientRequestIDHeader, inbound)
			ctx := context.WithValue(c.Request.Context(), ctxkey.ClientRequestID, inbound)
			requestLogger := logger.FromContext(ctx).With(zap.String("client_request_id", inbound))
			ctx = logger.IntoContext(ctx, requestLogger)
			c.Request = c.Request.WithContext(ctx)
			c.Next()
			return
		}

		id := uuid.New().String()
		c.Header(clientRequestIDHeader, id)
		ctx := context.WithValue(c.Request.Context(), ctxkey.ClientRequestID, id)
		requestLogger := logger.FromContext(ctx).With(zap.String("client_request_id", strings.TrimSpace(id)))
		ctx = logger.IntoContext(ctx, requestLogger)
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}
