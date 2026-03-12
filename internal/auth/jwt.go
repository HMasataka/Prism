package auth

import (
	"fmt"

	"github.com/golang-jwt/jwt/v5"
)

// Claims holds the custom JWT claims used by Prism.
type Claims struct {
	RoomID        string `json:"room_id"`
	ParticipantID string `json:"participant_id"`
	CanPublish    bool   `json:"can_publish"`
	jwt.RegisteredClaims
}

// Verifier is the interface for verifying JWT tokens.
type Verifier interface {
	Verify(tokenString string) (*Claims, error)
}

// JWTVerifier verifies JWT tokens using an HMAC secret.
type JWTVerifier struct {
	keyFunc jwt.Keyfunc
}

// NewJWTVerifier creates a JWTVerifier that validates tokens signed with the given HMAC secret.
func NewJWTVerifier(secret string) *JWTVerifier {
	return &JWTVerifier{
		keyFunc: func(token *jwt.Token) (interface{}, error) {
			if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
				return nil, fmt.Errorf("unexpected signing method: %v", token.Header["alg"])
			}
			return []byte(secret), nil
		},
	}
}

// Verify parses and validates tokenString, returning the Claims on success.
func (v *JWTVerifier) Verify(tokenString string) (*Claims, error) {
	claims := &Claims{}
	token, err := jwt.ParseWithClaims(tokenString, claims, v.keyFunc)
	if err != nil {
		return nil, err
	}
	if !token.Valid {
		return nil, fmt.Errorf("token is invalid")
	}
	if claims.RoomID == "" {
		return nil, fmt.Errorf("token missing room_id claim")
	}
	if claims.ParticipantID == "" {
		return nil, fmt.Errorf("token missing participant_id claim")
	}
	return claims, nil
}
