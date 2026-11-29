package users

import (
	"context"
	"errors"
	"strings"

	"food-truck-api-go/internal/apperror"
	"food-truck-api-go/internal/postgres"
	"food-truck-api-go/internal/shared"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

func (a *Service) saveUser(ctx context.Context, body shared.Object, routeID string, actorID string, fields string, required string) (any, error) {
	var err error
	if len(body) == 0 {
		return nil, apperror.Bad("Debe enviar al menos un campo para actualizar")
	}
	if err = shared.ValidateFields(body, required); err != nil {
		return nil, err
	}
	for _, k := range []string{"username", "dni", "firstName", "lastName"} {
		if v, ok := body[k]; ok && v != nil {
			s, ok := v.(string)
			if !ok {
				return nil, apperror.Bad(k + " must be a string")
			}
			if k == "username" {
				s = strings.ToLower(strings.TrimSpace(s))
				if len(s) < 3 || len(s) > 50 {
					return nil, apperror.Bad("username inválido")
				}
			}
			if k == "dni" && !shared.DNIPattern.MatchString(s) {
				return nil, apperror.Bad("dni debe tener 8 dígitos")
			}
			body[k] = strings.TrimSpace(s)
		}
	}
	if raw, ok := body["password"]; ok {
		pwd := shared.String(raw)
		if len(pwd) < 8 || len(pwd) > 72 {
			return nil, apperror.Bad("La contraseña debe tener entre 8 y 72 bytes")
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(pwd), 12)
		if err != nil {
			return nil, err
		}
		body["password"] = string(hash)
	}
	id := routeID
	return postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (any, error) {
		if id != "" && (body["status"] == "INACTIVE" || body["userRole"] != nil) {
			if _, err := lockAdminUsers(ctx, tx); err != nil {
				return nil, err
			}
			var last bool
			err := isLastActiveAdmin(ctx, tx, id, &last)
			if err != nil {
				return nil, err
			}
			if last && (body["status"] == "INACTIVE" || body["userRole"] != "ADMIN") {
				return nil, apperror.Conflict("Debe existir al menos un administrador activo")
			}
		}
		saved, err := writeUser(ctx, tx, id, body)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, apperror.Missing("Usuario no encontrado")
		}
		if err != nil {
			return nil, err
		}
		if id != "" && (fields == "password" || body["status"] == "INACTIVE") {
			if _, err := revokeUserRefreshTokens(ctx, tx, id); err != nil {
				return nil, err
			}
		}
		if fields == "password" {
			return shared.Object{"message": "Contraseña actualizada correctamente"}, nil
		}
		action := "UPDATE"
		if id == "" {
			action = "CREATE"
		}
		if err := postgres.RecordAudit(ctx, tx, action, "User", saved, actorID, ""); err != nil {
			return nil, err
		}
		return readPublicUser(ctx, tx, saved)
	})
}
