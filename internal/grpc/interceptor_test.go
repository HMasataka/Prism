package grpc

import (
	"context"
	"testing"
	"time"

	"github.com/HMasataka/Prism/internal/auth"
	"github.com/golang-jwt/jwt/v5"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const testSecret = "test-secret-key"

// makeToken generates a signed JWT for testing.
func makeToken(t *testing.T, roomID, participantID string, canPublish bool) string {
	t.Helper()
	claims := auth.Claims{
		RoomID:        roomID,
		ParticipantID: participantID,
		CanPublish:    canPublish,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString([]byte(testSecret))
	if err != nil {
		t.Fatalf("makeToken: sign failed: %v", err)
	}
	return signed
}

// fakeServerStream is a minimal grpc.ServerStream for testing the interceptor.
type fakeServerStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (f *fakeServerStream) Context() context.Context { return f.ctx }

func TestAuthStreamInterceptor_ValidToken(t *testing.T) {
	verifier := auth.NewJWTVerifier(testSecret)
	interceptor := authStreamInterceptor(verifier)

	token := makeToken(t, "room-1", "participant-1", true)
	md := metadata.Pairs("authorization", "Bearer "+token)
	ctx := metadata.NewIncomingContext(context.Background(), md)
	ss := &fakeServerStream{ctx: ctx}

	var capturedStream grpc.ServerStream
	handler := func(_ interface{}, stream grpc.ServerStream) error {
		capturedStream = stream
		return nil
	}

	err := interceptor(nil, ss, nil, handler)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	claims, ok := ClaimsFromContext(capturedStream.Context())
	if !ok {
		t.Fatal("expected claims in context, got none")
	}
	if claims.RoomID != "room-1" {
		t.Errorf("RoomID mismatch: got %q", claims.RoomID)
	}
	if claims.ParticipantID != "participant-1" {
		t.Errorf("ParticipantID mismatch: got %q", claims.ParticipantID)
	}
	if !claims.CanPublish {
		t.Error("expected CanPublish=true")
	}
}

func TestAuthStreamInterceptor_InvalidToken(t *testing.T) {
	verifier := auth.NewJWTVerifier(testSecret)
	interceptor := authStreamInterceptor(verifier)

	md := metadata.Pairs("authorization", "Bearer invalid.token.here")
	ctx := metadata.NewIncomingContext(context.Background(), md)
	ss := &fakeServerStream{ctx: ctx}

	err := interceptor(nil, ss, nil, func(_ interface{}, _ grpc.ServerStream) error {
		return nil
	})
	if err == nil {
		t.Fatal("expected error for invalid token, got nil")
	}
	st, ok := status.FromError(err)
	if !ok {
		t.Fatalf("expected gRPC status error, got %T", err)
	}
	if st.Code() != codes.Unauthenticated {
		t.Errorf("expected Unauthenticated, got %v", st.Code())
	}
}

func TestAuthStreamInterceptor_MissingAuthHeader(t *testing.T) {
	verifier := auth.NewJWTVerifier(testSecret)
	interceptor := authStreamInterceptor(verifier)

	md := metadata.Pairs("other-header", "value")
	ctx := metadata.NewIncomingContext(context.Background(), md)
	ss := &fakeServerStream{ctx: ctx}

	err := interceptor(nil, ss, nil, func(_ interface{}, _ grpc.ServerStream) error {
		return nil
	})
	if err == nil {
		t.Fatal("expected error for missing authorization header, got nil")
	}
	st, ok := status.FromError(err)
	if !ok {
		t.Fatalf("expected gRPC status error, got %T", err)
	}
	if st.Code() != codes.Unauthenticated {
		t.Errorf("expected Unauthenticated, got %v", st.Code())
	}
}

func TestAuthStreamInterceptor_MissingMetadata(t *testing.T) {
	verifier := auth.NewJWTVerifier(testSecret)
	interceptor := authStreamInterceptor(verifier)

	// No metadata in context.
	ss := &fakeServerStream{ctx: context.Background()}

	err := interceptor(nil, ss, nil, func(_ interface{}, _ grpc.ServerStream) error {
		return nil
	})
	if err == nil {
		t.Fatal("expected error for missing metadata, got nil")
	}
	st, ok := status.FromError(err)
	if !ok {
		t.Fatalf("expected gRPC status error, got %T", err)
	}
	if st.Code() != codes.Unauthenticated {
		t.Errorf("expected Unauthenticated, got %v", st.Code())
	}
}

func TestAuthStreamInterceptor_NoBearerScheme(t *testing.T) {
	verifier := auth.NewJWTVerifier(testSecret)
	interceptor := authStreamInterceptor(verifier)

	token := makeToken(t, "room-1", "participant-1", true)
	// No "Bearer " prefix.
	md := metadata.Pairs("authorization", token)
	ctx := metadata.NewIncomingContext(context.Background(), md)
	ss := &fakeServerStream{ctx: ctx}

	err := interceptor(nil, ss, nil, func(_ interface{}, _ grpc.ServerStream) error {
		return nil
	})
	if err == nil {
		t.Fatal("expected error for non-Bearer authorization, got nil")
	}
	st, ok := status.FromError(err)
	if !ok {
		t.Fatalf("expected gRPC status error, got %T", err)
	}
	if st.Code() != codes.Unauthenticated {
		t.Errorf("expected Unauthenticated, got %v", st.Code())
	}
}

func TestClaimsFromContext_NoClaims(t *testing.T) {
	claims, ok := ClaimsFromContext(context.Background())
	if ok {
		t.Error("expected ok=false for context without claims")
	}
	if claims != nil {
		t.Errorf("expected nil claims, got %v", claims)
	}
}
