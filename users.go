package main

import (
	"errors"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

func (a *application) userRoutes(r fiber.Router) {
	route(r, "GET", "/users", 200, a.users, a.auth(managers))
	route(r, "GET", "/users/:id", 200, func(c fiber.Ctx) (any, error) {
		return readJSON(c.Context(), a.pool, `SELECT to_jsonb(u)-'password' FROM users u WHERE id=$1`, c.Params("id"))
	}, a.auth(managers))
	for _, x := range []struct {
		method, path, fields, required string
		status                         int
	}{
		{"POST", "/users", "username dni firstName lastName userRole status password", "username dni userRole password", 201},
		{"PATCH", "/users/:id", "username dni firstName lastName userRole", "", 200},
		{"PATCH", "/users/:id/status", "status", "status", 200},
		{"PATCH", "/users/:id/password", "password", "password", 200},
	} {
		route(r, x.method, x.path, x.status, func(c fiber.Ctx) (any, error) { return a.saveUser(c, x.fields, x.required) }, a.auth("ADMIN"))
	}
}
func (a *application) users(c fiber.Ctx) (any, error) {
	page, size, order, err := pageData(c, "createdAt", "desc", "username", "firstName", "createdAt", "updatedAt")
	if err != nil {
		return nil, err
	}
	var f filters
	if s := c.Query("search"); s != "" {
		f.add(s, `(strpos(lower(u.username),lower($%[1]d))>0 OR strpos(u.dni,$%[1]d)>0 OR strpos(lower(u."firstName"),lower($%[1]d))>0 OR strpos(lower(u."lastName"),lower($%[1]d))>0)`)
	}
	if s := c.Query("status"); s != "" {
		f.add(s, `u.status=$%d`)
	}
	if s := c.Query("userRole"); s != "" {
		f.add(s, `u."userRole"=$%d`)
	}
	return paginated(c.Context(), a.pool, f, page, size, `SELECT u.id,u.username,u."firstName",u."createdAt",u."updatedAt",to_jsonb(u)-'password' AS payload FROM users u`, order)
}

func (a *application) saveUser(c fiber.Ctx, fields, required string) (any, error) {
	body, err := requestBody(c, strings.Fields(fields)...)
	if err != nil {
		return nil, err
	}
	if len(body) == 0 {
		return nil, bad("Debe enviar al menos un campo para actualizar")
	}
	if err = validateCatalog(body, required); err != nil {
		return nil, err
	}
	for _, k := range []string{"username", "dni", "firstName", "lastName"} {
		if v, ok := body[k]; ok && v != nil {
			s, ok := v.(string)
			if !ok {
				return nil, bad(k + " must be a string")
			}
			if k == "username" {
				s = strings.ToLower(strings.TrimSpace(s))
				if len(s) < 3 || len(s) > 50 {
					return nil, bad("username inválido")
				}
			}
			if k == "dni" && !dniPattern.MatchString(s) {
				return nil, bad("dni debe tener 8 dígitos")
			}
			body[k] = strings.TrimSpace(s)
		}
	}
	if raw, ok := body["password"]; ok {
		pwd := str(raw)
		if len(pwd) < 8 || len(pwd) > 72 {
			return nil, bad("La contraseña debe tener entre 8 y 72 bytes")
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(pwd), 12)
		if err != nil {
			return nil, err
		}
		body["password"] = string(hash)
	}
	ctx, id := c.Context(), c.Params("id")
	return inTx(ctx, a, func(tx pgx.Tx) (any, error) {
		if id != "" && (body["status"] == "INACTIVE" || body["userRole"] != nil) {
			if _, err := tx.Exec(ctx, `LOCK TABLE users IN SHARE ROW EXCLUSIVE MODE`); err != nil {
				return nil, err
			}
			var last bool
			err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id=$1 AND "userRole"='ADMIN' AND status='ACTIVE')
    AND NOT EXISTS(SELECT 1 FROM users WHERE id<>$1 AND "userRole"='ADMIN' AND status='ACTIVE')`, id).Scan(&last)
			if err != nil {
				return nil, err
			}
			if last && (body["status"] == "INACTIVE" || body["userRole"] != "ADMIN") {
				return nil, conflict("Debe existir al menos un administrador activo")
			}
		}
		saved, err := writeCatalog(ctx, tx, "users", id, body, true)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, missing("Usuario no encontrado")
		}
		if err != nil {
			return nil, err
		}
		if id != "" && (fields == "password" || body["status"] == "INACTIVE") {
			if _, err := tx.Exec(ctx, `DELETE FROM refresh_tokens WHERE "userId"=$1`, id); err != nil {
				return nil, err
			}
		}
		if fields == "password" {
			return object{"message": "Contraseña actualizada correctamente"}, nil
		}
		action := "UPDATE"
		if id == "" {
			action = "CREATE"
		}
		if err := audit(ctx, tx, action, "User", saved, currentUser(c).ID, ""); err != nil {
			return nil, err
		}
		return readJSON(ctx, tx, `SELECT to_jsonb(u)-'password' FROM users u WHERE id=$1`, saved)
	})
}
