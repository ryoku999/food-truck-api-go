package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log/slog"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"food-truck-api-go/internal/db"

	"github.com/gofiber/fiber/v3"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/crypto/bcrypt"
)

const actorKey = "actor"
const managers = "ADMIN MANAGER"
const operators = "ADMIN MANAGER CASHIER WAITER"
const cashiers = "ADMIN MANAGER CASHIER"
const waiters = "ADMIN MANAGER WAITER"

type user struct {
	ID        string  `json:"id"`
	Username  string  `json:"username"`
	DNI       string  `json:"dni"`
	FirstName *string `json:"firstName"`
	LastName  *string `json:"lastName"`
	Role      string  `json:"userRole"`
	Status    string  `json:"status"`
}

func currentUser(c fiber.Ctx) *user { return c.Locals(actorKey).(*user) }
func scanUser(row pgx.Row, extra ...any) (*user, error) {
	u := new(user)
	destinations := []any{&u.ID, &u.Username, &u.DNI, &u.FirstName, &u.LastName, &u.Role, &u.Status}
	err := row.Scan(append(destinations, extra...)...)
	return u, err
}

const userColumns = `id::text,username,dni,"firstName","lastName","userRole","status"`

type accessClaims struct {
	Role string `json:"userRole"`
	jwt.RegisteredClaims
}

func duration(s string) time.Duration {
	if strings.HasSuffix(s, "d") || strings.HasSuffix(s, "w") {
		v, err := strconv.Atoi(s[:len(s)-1])
		if err != nil || v < 1 || v > 3650 {
			return 0
		}
		n := 24 * time.Hour
		if strings.HasSuffix(s, "w") {
			n *= 7
		}
		return time.Duration(v) * n
	}
	d, _ := time.ParseDuration(s)
	return d
}

func signAccess(u *user) (string, error) {
	now := time.Now()
	claims := accessClaims{Role: u.Role, RegisteredClaims: jwt.RegisteredClaims{
		Subject: u.ID, Issuer: env("JWT_ISSUER", "food-truck-api"),
		Audience:  jwt.ClaimStrings{env("JWT_AUDIENCE", "food-truck-clients")},
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(now.Add(duration(env("JWT_EXPIRES_IN", "15m")))),
	}}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(os.Getenv("JWT_SECRET")))
}

func (a *application) accessUser(ctx context.Context, raw string) (*user, error) {
	if raw == "" {
		return nil, unauthorized("Se requiere autenticacion")
	}
	claims := new(accessClaims)
	_, err := jwt.ParseWithClaims(raw, claims, func(*jwt.Token) (any, error) { return []byte(os.Getenv("JWT_SECRET")), nil },
		jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired(), jwt.WithIssuer(env("JWT_ISSUER", "food-truck-api")), jwt.WithAudience(env("JWT_AUDIENCE", "food-truck-clients")))
	if errors.Is(err, jwt.ErrTokenExpired) {
		return nil, &apiError{status: 401, code: "ACCESS_TOKEN_EXPIRED", message: "El token de acceso ha expirado"}
	}
	_, idErr := uuid.Parse(claims.Subject)
	if err != nil || idErr != nil {
		return nil, &apiError{status: 401, code: "ACCESS_TOKEN_INVALID", message: "El token de acceso no es valido"}
	}
	u, err := scanUser(a.pool.QueryRow(ctx, `SELECT `+userColumns+` FROM users WHERE id=$1`, claims.Subject))
	if errors.Is(err, pgx.ErrNoRows) || err == nil && u.Status != "ACTIVE" {
		return nil, unauthorized("La cuenta no esta activa")
	}
	return u, err
}

func (a *application) auth(roles ...string) fiber.Handler {
	allowed := strings.Fields(strings.Join(roles, " "))
	return func(c fiber.Ctx) error {
		ctx, cancel := context.WithTimeout(c.Context(), 5*time.Second)
		defer cancel()
		u, err := a.accessUser(ctx, c.Cookies(env("AUTH_ACCESS_COOKIE_NAME", "food-truck-access")))
		if err != nil {
			return err
		}
		if len(allowed) > 0 && !has(allowed, u.Role) {
			return &apiError{status: 403, message: "No tienes permisos para esta accion"}
		}
		c.Locals(actorKey, u)
		return c.Next()
	}
}
func has(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}
func (a *application) databaseHealthy(ctx context.Context) bool {
	ok, err := db.New(a.pool).DatabaseHealth(ctx)
	return err == nil && ok
}

func newToken() (string, error) {
	b := make([]byte, 32)
	_, err := rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b), err
}
func hashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}
func saveRefresh(ctx context.Context, tx pgx.Tx, id string, token string) error {
	userID, err := uuid.Parse(id)
	if err != nil {
		return err
	}
	return db.New(tx).CreateRefreshToken(ctx, db.CreateRefreshTokenParams{
		UserId: pgtype.UUID{Bytes: userID, Valid: true}, TokenHash: hashToken(token),
		ExpiresAt: pgtype.Timestamp{Time: time.Now().UTC().Add(duration(env("JWT_REFRESH_EXPIRES_IN", "7d"))), Valid: true},
	})
}

func cookies(c fiber.Ctx, access, refresh string) {
	expiry := time.Now()
	for _, token := range []struct {
		name, value string
		age         time.Duration
	}{
		{env("AUTH_ACCESS_COOKIE_NAME", "food-truck-access"), access, duration(env("JWT_EXPIRES_IN", "15m"))},
		{env("AUTH_REFRESH_COOKIE_NAME", "food-truck-refresh"), refresh, duration(env("JWT_REFRESH_EXPIRES_IN", "7d"))},
	} {
		maxAge := int(token.age / time.Second)
		expires := expiry.Add(token.age)
		if token.value == "" {
			expires = time.Unix(1, 0).UTC()
			maxAge = -1
		}
		c.Cookie(&fiber.Cookie{Name: token.name, Value: token.value, Path: "/", HTTPOnly: true, Secure: env("AUTH_COOKIE_SECURE", "false") == "true", SameSite: env("AUTH_COOKIE_SAME_SITE", "lax"), MaxAge: maxAge, Expires: expires})
	}
}

func audit(ctx context.Context, q querier, action, entity, id, actor, description string) error {
	_, err := q.Exec(ctx, `INSERT INTO audit_logs (action,entity,"entityId","userId",description) VALUES ($1,$2,NULLIF($3,''),NULLIF($4,'')::uuid,NULLIF($5,''))`, action, entity, id, actor, description)
	return err
}

func (a *application) login(c fiber.Ctx) (any, error) {
	body, err := requestBody(c, "username", "password")
	if err != nil {
		return nil, err
	}
	name, password := strings.ToLower(trim(body["username"])), str(body["password"])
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
		return nil, &apiError{status: 400, message: issues}
	}
	ctx := c.Context()
	var hash string
	u, err := scanUser(a.pool.QueryRow(ctx, `SELECT `+userColumns+`,password FROM users WHERE username=$1`, name), &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, unauthorized("Credenciales incorrectas")
	}
	if err != nil {
		return nil, err
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		return nil, unauthorized("Credenciales incorrectas")
	}
	if u.Status != "ACTIVE" {
		return nil, unauthorized("La cuenta no esta activa")
	}
	access, err := signAccess(u)
	if err != nil {
		return nil, err
	}
	refresh, err := newToken()
	if err != nil {
		return nil, err
	}
	_, err = inTx(ctx, a, func(tx pgx.Tx) (bool, error) {
		if err := saveRefresh(ctx, tx, u.ID, refresh); err != nil {
			return false, err
		}
		return true, audit(ctx, tx, "LOGIN", "User", u.ID, u.ID, "")
	})
	if err != nil {
		return nil, err
	}
	cookies(c, access, refresh)
	return u, nil
}

func (a *application) logout(c fiber.Ctx) (any, error) {
	raw := c.Cookies(env("AUTH_REFRESH_COOKIE_NAME", "food-truck-refresh"))
	if raw != "" {
		ctx := c.Context()
		_, err := inTx(ctx, a, func(tx pgx.Tx) (bool, error) {
			id, err := db.New(tx).ConsumeRefreshToken(ctx, hashToken(raw))
			if errors.Is(err, pgx.ErrNoRows) {
				return false, nil
			}
			if err != nil {
				return false, err
			}
			return true, audit(ctx, tx, "LOGOUT", "User", id.String(), id.String(), "")
		})
		if err != nil {
			return nil, err
		}
	}
	cookies(c, "", "")
	return object{"message": "Sesion cerrada correctamente"}, nil
}

func (a *application) refresh(c fiber.Ctx) (any, error) {
	raw := c.Cookies(env("AUTH_REFRESH_COOKIE_NAME", "food-truck-refresh"))
	if raw == "" {
		return nil, unauthorized("No se encontro el refresh token")
	}
	ctx := c.Context()
	var resultError error
	var access, refresh string
	_, err := inTx(ctx, a, func(tx pgx.Tx) (bool, error) {
		var id string
		var expires time.Time
		err := tx.QueryRow(ctx, `SELECT "userId"::text,"expiresAt" FROM refresh_tokens WHERE "tokenHash"=$1 FOR UPDATE`, hashToken(raw)).Scan(&id, &expires)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, unauthorized("El refresh token no es valido")
		}
		if err != nil {
			return false, err
		}
		if !expires.After(time.Now()) {
			resultError = unauthorized("El refresh token ha expirado")
			_, err = db.New(tx).ConsumeRefreshToken(ctx, hashToken(raw))
			return false, err
		}
		u, err := scanUser(tx.QueryRow(ctx, `SELECT `+userColumns+` FROM users WHERE id=$1`, id))
		if err != nil {
			return false, err
		}
		if u.Status != "ACTIVE" {
			return false, unauthorized("La cuenta no esta activa")
		}
		if _, err = db.New(tx).ConsumeRefreshToken(ctx, hashToken(raw)); err != nil {
			return false, err
		}
		if refresh, err = newToken(); err != nil {
			return false, err
		}
		if err = saveRefresh(ctx, tx, id, refresh); err != nil {
			return false, err
		}
		access, err = signAccess(u)
		return true, err
	})
	if err == nil {
		err = resultError
	}
	if err != nil {
		cookies(c, "", "")
		return nil, err
	}
	cookies(c, access, refresh)
	return object{"message": "Token refrescado"}, nil
}

var dniPattern = regexp.MustCompile("^[0-9]{8}$")

func (a *application) bootstrapAdmin(ctx context.Context) error {
	username := strings.ToLower(strings.TrimSpace(os.Getenv("BOOTSTRAP_ADMIN_USERNAME")))
	dni := os.Getenv("BOOTSTRAP_ADMIN_DNI")
	firstName := strings.TrimSpace(os.Getenv("BOOTSTRAP_ADMIN_FIRST_NAME"))
	password := os.Getenv("BOOTSTRAP_ADMIN_PASSWORD")
	if len(username) < 3 || len(username) > 50 || !dniPattern.MatchString(dni) || len(password) < 8 || len(password) > 72 {
		return errors.New("revisa BOOTSTRAP_ADMIN_USERNAME, BOOTSTRAP_ADMIN_DNI y BOOTSTRAP_ADMIN_PASSWORD")
	}
	raw, err := bcrypt.GenerateFromPassword([]byte(password), 12)
	if err != nil {
		return err
	}
	created, err := inTx(ctx, a, func(tx pgx.Tx) (bool, error) {
		if _, err := tx.Exec(ctx, `LOCK TABLE users IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			return false, err
		}
		var id string
		err := tx.QueryRow(ctx, `INSERT INTO users (username,dni,password,"firstName","userRole")
  SELECT $1,$2,$3,NULLIF($4,''),'ADMIN' WHERE NOT EXISTS
    (SELECT 1 FROM users WHERE "userRole"='ADMIN' AND status='ACTIVE') RETURNING id::text`, username, dni, string(raw), firstName).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return true, audit(ctx, tx, "CREATE", "User", id, id, "Creación del administrador inicial")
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

func (a *application) tokenCleanup(ctx context.Context) {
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
			err := db.New(a.pool).PurgeExpiredTokens(deadline)
			cancel()
			if err != nil {
				slog.Error("Error en la limpieza de tokens expirados")
			}
		}
	}
}
