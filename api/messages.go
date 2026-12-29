package api

import "github.com/freddiehdxd/keel/ui"

// The sentence that goes with each error code Keel's API middleware and
// helpers use. A site translates them by registering the same keys for
// another language.
func init() {
	ui.Register(ui.DefaultLang, map[string]string{
		"api.error.unauthorized":             "A valid access token is required. Send it in the Authorization header, as: Bearer followed by the token.",
		"api.error.insufficient_scope":       "This token is not allowed to do that.",
		"api.error.insufficient_scope.named": "This token is not allowed to do that. It needs the scope %s.", // scope
		"api.error.rate_limited":             "Too many requests. Wait a moment and try again.",
		"api.error.unavailable":              "The service is temporarily unavailable. Try again shortly.",
		"api.error.server":                   "Something went wrong on our side. Try again in a moment.",
		"api.error.not_found":                "There is nothing at this address.",
		"api.error.method_not_allowed":       "This address does not accept that method.",
		"api.error.unsupported_media_type":   "Send the request body as JSON, with the header Content-Type: application/json.",
		"api.error.too_large":                "The request body is too large.",
		"api.error.bad_json":                 "The request body must be one valid JSON value.",
		"api.error.unknown_field":            "The request body has a field that is not accepted here.",
		"api.error.unknown_field.named":      "The request body has a field that is not accepted here: %s.", // field name
		"api.error.invalid_field":            "The request body has a value of the wrong type.",
		"api.error.invalid_field.named":      "The field %s has a value of the wrong type.", // field name
		"api.error.bad_request":              "The request could not be understood.",
		"api.error.forbidden":                "The request was refused.",
		"api.error.error":                    "The request failed.",
		"api.error.bad_limit":                "The limit must be a whole number, 1 or more.",
		"api.error.bad_cursor":               "The cursor is not one this list gave out.",
	})
}
