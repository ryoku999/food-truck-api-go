package auth

import (
	"net/http"

	"food-truck-api-go/internal/apperror"
)

type accessErrorCode string

const (
	accessTokenExpired accessErrorCode = "ACCESS_TOKEN_EXPIRED"
	accessTokenInvalid accessErrorCode = "ACCESS_TOKEN_INVALID"
)

func unauthorizedAccess(code accessErrorCode, message string) error {
	return &apperror.Error{Status: http.StatusUnauthorized, Code: string(code), Message: message}
}
