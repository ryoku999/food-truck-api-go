package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"log/slog"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"food-truck-api-go/internal/apperror"
	"food-truck-api-go/internal/config"
	"food-truck-api-go/internal/postgres"
	"food-truck-api-go/internal/shared"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/crypto/bcrypt"
)

const Managers = "ADMIN MANAGER"

const Operators = "ADMIN MANAGER CASHIER WAITER"

const Cashiers = "ADMIN MANAGER CASHIER"

const Waiters = "ADMIN MANAGER WAITER"

type User struct {
	ID        string  `json:"id"`
	Username  string  `json:"username"`
	DNI       string  `json:"dni"`
	FirstName *string `json:"firstName"`
	LastName  *string `json:"lastName"`
	Role      string  `json:"userRole"`
	Status    string  `json:"status"`
}

type accessClaims struct {
	Role string `json:"userRole"`
	jwt.RegisteredClaims
}

func signAccess(u *User) (string, error) {
	now := time.Now()
	claims := accessClaims{Role: u.Role, RegisteredClaims: jwt.RegisteredClaims{
		Subject: u.ID, Issuer: config.Get("JWT_ISSUER", "food-truck-api"),
		Audience:  jwt.ClaimStrings{config.Get("JWT_AUDIENCE", "food-truck-clients")},
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(now.Add(config.Duration(config.Get("JWT_EXPIRES_IN", "15m")))),
	}}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(os.Getenv("JWT_SECRET")))
}

func (a *Service) AccessUser(ctx context.Context, raw string) (*User, error) {
	if raw == "" {
		return nil, apperror.Unauthorized("Se requiere autenticacion")
	}
	claims := new(accessClaims)
	_, err := jwt.ParseWithClaims(raw, claims, func(*jwt.Token) (any, error) { return []byte(os.Getenv("JWT_SECRET")), nil },
		jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired(), jwt.WithIssuer(config.Get("JWT_ISSUER", "food-truck-api")), jwt.WithAudience(config.Get("JWT_AUDIENCE", "food-truck-clients")))
	if errors.Is(err, jwt.ErrTokenExpired) {
		return nil, unauthorizedAccess(accessTokenExpired, "El token de acceso ha expirado")
	}
	id, idErr := uuid.Parse(claims.Subject)
	if err != nil || idErr != nil {
		return nil, unauthorizedAccess(accessTokenInvalid, "El token de acceso no es valido")
	}
	u, err := findUser(ctx, a.pool, pgtype.UUID{Bytes: id, Valid: true})
	if errors.Is(err, pgx.ErrNoRows) || err == nil && u.Status != "ACTIVE" {
		return nil, apperror.Unauthorized("La cuenta no esta activa")
	}
	return u, err
}

func newToken() (string, error) {
	b := make([]byte, 32)
	_, err := rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b), err
}

func (a *Service) BootstrapAdmin(ctx context.Context) error {
	username := strings.ToLower(strings.TrimSpace(os.Getenv("BOOTSTRAP_ADMIN_USERNAME")))
	dni := os.Getenv("BOOTSTRAP_ADMIN_DNI")
	firstName := strings.TrimSpace(os.Getenv("BOOTSTRAP_ADMIN_FIRST_NAME"))
	password := os.Getenv("BOOTSTRAP_ADMIN_PASSWORD")
	if len(username) < 3 || len(username) > 50 || !shared.DNIPattern.MatchString(dni) || len(password) < 8 || len(password) > 72 {
		return errors.New("revisa BOOTSTRAP_ADMIN_USERNAME, BOOTSTRAP_ADMIN_DNI y BOOTSTRAP_ADMIN_PASSWORD")
	}
	raw, err := bcrypt.GenerateFromPassword([]byte(password), 12)
	if err != nil {
		return err
	}
	created, err := postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (bool, error) {
		if _, err := lockAdminUsers(ctx, tx); err != nil {
			return false, err
		}
		var id string
		err := insertInitialAdmin(ctx, tx, username, dni, string(raw), firstName, &id)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return true, postgres.RecordAudit(ctx, tx, "CREATE", "User", id, id, "Creación del administrador inicial")
	})
	if err == nil {
		if created {
			slog.Info("Administrador inicial creado")
		} else {
			slog.Info("Ya existe un administrador activo")
		}
	}
	return err
}

func (a *Service) CleanupTokens(ctx context.Context) {
	lima, err := time.LoadLocation("America/Lima")
	if err != nil {
		slog.Error("Zona horaria del cron no disponible")
		return
	}
	for {
		now := time.Now().In(lima)
		next := time.Date(now.Year(), now.Month(), now.Day(), 3, 0, 0, 0, lima)
		if !next.After(now) {
			next = next.AddDate(0, 0, 1)
		}
		timer := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			deadline, cancel := context.WithTimeout(ctx, 30*time.Second)
			err := purgeExpiredTokens(deadline, a.pool)
			cancel()
			if err != nil {
				slog.Error("Error en la limpieza de tokens expirados")
			}
		}
	}
}

type sessionTokens struct{ access, refresh string }

func (a *Service) startSession(ctx context.Context, body shared.Object) (*User, sessionTokens, error) {
	name, password := strings.ToLower(shared.Trim(body["username"])), shared.String(body["password"])
	var issues []string
	if name == "" {
		issues = append(issues, "username should not be empty")
	}
	if utf8.RuneCountInString(name) > 50 {
		issues = append(issues, "username must be shorter than or equal to 50 characters")
	}
	if utf8.RuneCountInString(password) < 8 {
		issues = append(issues, "password must be longer than or equal to 8 characters")
	}
	if len(password) > 72 {
		issues = append(issues, "password must be shorter than or equal to 72 characters")
	}
	if len(issues) > 0 {
		return nil, sessionTokens{}, &apperror.Error{Status: 400, Message: issues}
	}
	u, hash, err := findLoginUser(ctx, a.pool, name)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, sessionTokens{}, apperror.Unauthorized("Credenciales incorrectas")
	}
	if err != nil {
		return nil, sessionTokens{}, err
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		return nil, sessionTokens{}, apperror.Unauthorized("Credenciales incorrectas")
	}
	if u.Status != "ACTIVE" {
		return nil, sessionTokens{}, apperror.Unauthorized("La cuenta no esta activa")
	}
	access, err := signAccess(u)
	if err != nil {
		return nil, sessionTokens{}, err
	}
	refresh, err := newToken()
	if err != nil {
		return nil, sessionTokens{}, err
	}
	_, err = postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (bool, error) {
		if err := saveRefresh(ctx, tx, u.ID, refresh); err != nil {
			return false, err
		}
		return true, postgres.RecordAudit(ctx, tx, "LOGIN", "User", u.ID, u.ID, "")
	})
	if err != nil {
		return nil, sessionTokens{}, err
	}
	return u, sessionTokens{access, refresh}, nil
}

func (a *Service) endSession(ctx context.Context, raw string) error {
	if raw != "" {
		_, err := postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (bool, error) {
			id, err := consumeRefreshToken(ctx, tx, raw)
			if errors.Is(err, pgx.ErrNoRows) {
				return false, nil
			}
			if err != nil {
				return false, err
			}
			return true, postgres.RecordAudit(ctx, tx, "LOGOUT", "User", id.String(), id.String(), "")
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (a *Service) renewSession(ctx context.Context, raw string) (sessionTokens, error) {
	var resultError error
	var access, refresh string
	_, err := postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (bool, error) {
		token, err := lockRefreshToken(ctx, tx, raw)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, apperror.Unauthorized("El refresh token no es valido")
		}
		if err != nil {
			return false, err
		}
		if !token.expiresAt.After(time.Now()) {
			resultError = apperror.Unauthorized("El refresh token ha expirado")
			_, err = consumeRefreshToken(ctx, tx, raw)
			return false, err
		}
		u, err := findUser(ctx, tx, token.userID)
		if err != nil {
			return false, err
		}
		if u.Status != "ACTIVE" {
			return false, apperror.Unauthorized("La cuenta no esta activa")
		}
		if _, err = consumeRefreshToken(ctx, tx, raw); err != nil {
			return false, err
		}
		if refresh, err = newToken(); err != nil {
			return false, err
		}
		if err = saveRefresh(ctx, tx, u.ID, refresh); err != nil {
			return false, err
		}
		access, err = signAccess(u)
		return true, err
	})
	if err == nil {
		err = resultError
	}
	if err != nil {
		return sessionTokens{}, err
	}
	return sessionTokens{access, refresh}, nil
}
