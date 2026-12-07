package core

import "fmt"

// DeliveryRejection contains only provider status fields, never response bodies,
// request URLs or credentials.
type DeliveryRejection struct {
	HTTPStatus int
	Code       string
}

func (e *DeliveryRejection) Error() string {
	return fmt.Sprintf("delivery rejected (HTTP %d, code %s)", e.HTTPStatus, e.SafeCode())
}

func (e *DeliveryRejection) SafeCode() string {
	if len(e.Code) > 64 {
		return ""
	}
	for _, c := range e.Code {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '.' || c == '_' || c == '-') {
			return ""
		}
	}
	return e.Code
}
