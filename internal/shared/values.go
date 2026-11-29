package shared

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"food-truck-api-go/internal/apperror"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

const JSONTime = "2006-01-02T15:04:05.000Z"

func Timestamp() string { return time.Now().UTC().Format(JSONTime) }

func Contains(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}

func HashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

var DNIPattern = regexp.MustCompile("^[0-9]{8}$")

type Object = map[string]any

func String(v any) string { s, _ := v.(string); return s }

func Trim(v any) string { return strings.TrimSpace(String(v)) }

func ValidateFields(body Object, required string) error {
	var issues []string
	for _, k := range strings.Fields(required) {
		if body[k] == nil {
			issues = append(issues, k+" should not be empty")
		}
	}
	for key, v := range body {
		if v == nil {
			continue
		}
		switch key {
		case "name", "description", "tradeName", "documentNumber", "address", "email", "phone", "customerName", "customerPhone", "notes", "currencyCode":
			value, ok := v.(string)
			if !ok || (key == "name" && strings.TrimSpace(value) == "") || len(value) > 4000 {
				issues = append(issues, key+" must be a valid string")
				continue
			}
			body[key] = strings.TrimSpace(value)
		case "active", "available", "featured", "required", "isPrimary":
			if _, ok := v.(bool); !ok {
				issues = append(issues, key+" must be a boolean value")
			}
		case "sortOrder", "minSelections", "maxSelections", "capacity", "number", "quantity":
			n, ok := v.(json.Number)
			val, err := n.Int64()
			if !ok || err != nil || val < 0 || val > 2147483647 || (val == 0 && Contains([]string{"capacity", "number", "quantity"}, key)) {
				issues = append(issues, key+" must be a valid integer")
			}
		case "basePrice", "price", "priceDelta", "additionalPrice":
			n, err := Money(v, key == "priceDelta")
			if err != nil {
				issues = append(issues, key+" must be a valid amount")
			} else {
				body[key] = n.String()
			}
		case "diningAreaId", "productionAreaId", "categoryId", "fileId", "productId", "modifierGroupId":
			if _, err := uuid.Parse(String(v)); err != nil {
				issues = append(issues, key+" must be a UUID")
			}
		}
	}
	if len(issues) > 0 {
		return &apperror.Error{Status: 400, Message: issues}
	}
	return nil
}

func Money(value any, allowNegative bool) (decimal.Decimal, error) {
	raw := String(value)
	if n, ok := value.(json.Number); ok {
		raw = n.String()
	}
	d, err := decimal.NewFromString(raw)
	if err != nil || !d.Equal(d.Round(2)) || d.Abs().GreaterThan(decimal.RequireFromString("99999999.99")) || (!allowNegative && d.IsNegative()) {
		return decimal.Zero, apperror.Bad("Monto inválido")
	}
	return d, nil
}

func ValidReason(s string) bool { return strings.TrimSpace(s) != "" && len(s) <= 500 }

var Lima, _ = time.LoadLocation("America/Lima")
