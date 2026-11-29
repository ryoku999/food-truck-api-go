package apperror

import (
	"fmt"
)

type Error struct {
	Status  int
	Message any
	Code    string
}

func (e *Error) Error() string { return fmt.Sprint(e.Message) }

func Bad(message string) error { return &Error{Status: 400, Message: message} }

func Missing(message string) error { return &Error{Status: 404, Message: message} }

func Conflict(message string) error { return &Error{Status: 409, Message: message} }

func Unauthorized(message string) error { return &Error{Status: 401, Message: message} }
