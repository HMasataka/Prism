package cascade

import (
	"context"
	"crypto/subtle"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const cascadeSecretHeader = "x-cascade-secret"

// CascadeAuthStreamInterceptor returns a gRPC stream server interceptor that
// validates the shared secret from the "x-cascade-secret" metadata header using
// constant-time comparison. If secret is empty, authentication is skipped.
func CascadeAuthStreamInterceptor(secret string) grpc.StreamServerInterceptor {
	return func(srv interface{}, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if secret == "" {
			return handler(srv, ss)
		}

		md, ok := metadata.FromIncomingContext(ss.Context())
		if !ok {
			return status.Error(codes.Unauthenticated, "missing metadata")
		}

		values := md[cascadeSecretHeader]
		if len(values) == 0 {
			return status.Error(codes.Unauthenticated, "missing x-cascade-secret header")
		}

		if subtle.ConstantTimeCompare([]byte(values[0]), []byte(secret)) != 1 {
			return status.Error(codes.Unauthenticated, "invalid cascade secret")
		}

		return handler(srv, ss)
	}
}

// CascadeCredentials implements grpc.PerRPCCredentials and attaches the shared
// secret to outgoing RPC metadata. RequireTransportSecurity returns false so
// it can be used without TLS in v0.16 environments.
type CascadeCredentials struct {
	Secret string
}

// GetRequestMetadata returns metadata with the cascade secret header.
func (c CascadeCredentials) GetRequestMetadata(_ context.Context, _ ...string) (map[string]string, error) {
	return map[string]string{
		cascadeSecretHeader: c.Secret,
	}, nil
}

// RequireTransportSecurity returns false; TLS is not required for cascade peers.
func (c CascadeCredentials) RequireTransportSecurity() bool {
	return false
}
