package files

import (
	"time"

	"food-truck-api-go/internal/apperror"
	"food-truck-api-go/internal/httpapi"
	"food-truck-api-go/internal/modules/auth"
	"food-truck-api-go/internal/shared"

	"github.com/gofiber/fiber/v3"
)

func (a *Service) Register(r fiber.Router) {
	httpapi.Route(r, "POST", "/files/images", 201, a.handleUploadImage, a.auth.Require(auth.Managers))
	httpapi.Route(r, "GET", "/files/:id", 200, func(c fiber.Ctx) (any, error) {
		return a.findFile(c.Context(), c.Params("id"))
	}, a.auth.Require())
	httpapi.Route(r, "GET", "/files/:id/url", 200, func(c fiber.Ctx) (any, error) {
		u, err := a.presign(c.Context(), a.pool, c.Params("id"))
		return shared.Object{"url": u, "expiresInSeconds": int(a.storage.Expiry() / time.Second)}, err
	}, a.auth.Require())
	httpapi.Route(r, "DELETE", "/files/:id", 200, a.handleRemoveFile, a.auth.Require(auth.Managers))
}

func (a *Service) handleRemoveFile(c fiber.Ctx) (any, error) {
	return a.removeFile(c.Context(), c.Params("id"))
}

func (a *Service) handleUploadImage(c fiber.Ctx) (any, error) {
	form, err := c.MultipartForm()
	if err != nil || len(form.File["file"]) != 1 {
		return nil, apperror.Bad("La imagen es obligatoria")
	}
	for k := range form.Value {
		if k != "type" {
			return nil, apperror.Bad("property " + k + " should not exist")
		}
	}
	kind := c.FormValue("type")
	return a.storeImage(c.Context(), kind, form.File["file"][0])
}
