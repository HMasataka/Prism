package auth_test

import (
	"testing"
	"time"

	"github.com/HMasataka/Prism/internal/auth"
	"github.com/golang-jwt/jwt/v5"
)

const testSecret = "test-secret-key"

func makeToken(t *testing.T, secret string, claims auth.Claims) string {
	t.Helper()
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString([]byte(secret))
	if err != nil {
		t.Fatalf("failed to sign token: %v", err)
	}
	return signed
}

func TestVerify_ValidToken(t *testing.T) {
	v := auth.NewJWTVerifier(testSecret)
	claims := auth.Claims{
		RoomID:        "room1",
		ParticipantID: "user1",
		CanPublish:    true,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}
	tokenStr := makeToken(t, testSecret, claims)

	got, err := v.Verify(tokenStr)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if got.RoomID != "room1" {
		t.Errorf("expected RoomID=room1, got %q", got.RoomID)
	}
	if got.ParticipantID != "user1" {
		t.Errorf("expected ParticipantID=user1, got %q", got.ParticipantID)
	}
	if !got.CanPublish {
		t.Errorf("expected CanPublish=true")
	}
}

func TestVerify_ExpiredToken(t *testing.T) {
	v := auth.NewJWTVerifier(testSecret)
	claims := auth.Claims{
		RoomID:        "room1",
		ParticipantID: "user1",
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(-time.Hour)),
		},
	}
	tokenStr := makeToken(t, testSecret, claims)

	_, err := v.Verify(tokenStr)
	if err == nil {
		t.Fatal("expected error for expired token, got nil")
	}
}

func TestVerify_InvalidSignature(t *testing.T) {
	v := auth.NewJWTVerifier(testSecret)
	claims := auth.Claims{
		RoomID:        "room1",
		ParticipantID: "user1",
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}
	tokenStr := makeToken(t, "wrong-secret", claims)

	_, err := v.Verify(tokenStr)
	if err == nil {
		t.Fatal("expected error for invalid signature, got nil")
	}
}

func TestVerify_MissingClaims(t *testing.T) {
	v := auth.NewJWTVerifier(testSecret)

	// Missing RoomID
	claims := auth.Claims{
		ParticipantID: "user1",
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}
	tokenStr := makeToken(t, testSecret, claims)
	_, err := v.Verify(tokenStr)
	if err == nil {
		t.Fatal("expected error for missing room_id, got nil")
	}

	// Missing ParticipantID
	claims2 := auth.Claims{
		RoomID: "room1",
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}
	tokenStr2 := makeToken(t, testSecret, claims2)
	_, err = v.Verify(tokenStr2)
	if err == nil {
		t.Fatal("expected error for missing participant_id, got nil")
	}
}
