package auth

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"food-truck-api-go/internal/httpapi"

	"github.com/gofiber/fiber/v3"
	"github.com/golang-jwt/jwt/v5"
)

func TestAccessErrorContract(t *testing.T) {
	const cookieName = "contract-access"
	const secret = "contract-only-local-test-secret"
	t.Setenv("AUTH_ACCESS_COOKIE_NAME", cookieName)
	t.Setenv("JWT_SECRET", secret)
	t.Setenv("JWT_ISSUER", "contract-issuer")
	t.Setenv("JWT_AUDIENCE", "contract-client")

	const userID = "00000000-0000-4000-8000-000000000001"
	expired, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{
		Subject: userID, Issuer: "contract-issuer", Audience: jwt.ClaimStrings{"contract-client"},
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(-time.Minute)),
	}).SignedString([]byte(secret))
	if err != nil {
		t.Fatal(err)
	}

	app := fiber.New(fiber.Config{ErrorHandler: httpapi.HandleError})
	sessions := New(nil)
	sessions.Register(app.Group("/api"))
	for _, tc := range []struct {
		name, token, body string
	}{
		{"missing", "", `{"error":"Unauthorized","message":"Se requiere autenticacion","statusCode":401}`},
		{"invalid", "invalid-access-token", `{"code":"ACCESS_TOKEN_INVALID","message":"El token de acceso no es valido"}`},
		{"expired", expired, `{"code":"ACCESS_TOKEN_EXPIRED","message":"El token de acceso ha expirado"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/api/auth/me", nil)
			if tc.token != "" {
				req.Header.Set("Cookie", cookieName+"="+tc.token)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != 401 || strings.TrimSpace(string(body)) != tc.body {
				t.Fatalf("got %d %s, want 401 %s", resp.StatusCode, body, tc.body)
			}
		})
	}
}
