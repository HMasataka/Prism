package grpc

import (
	"context"
	"log/slog"
	"strings"

	"github.com/HMasataka/Prism/internal/auth"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// claimsKey is the context key type for auth.Claims.
type claimsKey struct{}

// ClaimsFromContext extracts auth.Claims from the context.
// Returns nil, false if no claims are present (auth disabled).
func ClaimsFromContext(ctx context.Context) (*auth.Claims, bool) {
	claims, ok := ctx.Value(claimsKey{}).(*auth.Claims)
	return claims, ok && claims != nil
}

// wrappedStream wraps grpc.ServerStream to override Context().
type wrappedStream struct {
	grpc.ServerStream
	ctx context.Context
}

// Context returns the wrapped context containing auth claims.
func (w *wrappedStream) Context() context.Context {
	return w.ctx
}

// authStreamInterceptor returns a gRPC stream server interceptor that validates
// JWT tokens from the "authorization" metadata header. On success, the parsed
// claims are stored in the stream context and accessible via ClaimsFromContext.
func authStreamInterceptor(verifier auth.Verifier) grpc.StreamServerInterceptor {
	return func(srv interface{}, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		md, ok := metadata.FromIncomingContext(ss.Context())
		if !ok {
			return status.Error(codes.Unauthenticated, "missing metadata")
		}

		values := md["authorization"]
		if len(values) == 0 {
			return status.Error(codes.Unauthenticated, "missing authorization header")
		}

		token := strings.TrimPrefix(values[0], "Bearer ")
		if token == values[0] {
			return status.Error(codes.Unauthenticated, "authorization header must use Bearer scheme")
		}

		claims, err := verifier.Verify(token)
		if err != nil {
			slog.Warn("grpc: token verification failed", "error", err)
			return status.Error(codes.Unauthenticated, "invalid or expired token")
		}

		ctx := context.WithValue(ss.Context(), claimsKey{}, claims)
		return handler(srv, &wrappedStream{ServerStream: ss, ctx: ctx})
	}
}
