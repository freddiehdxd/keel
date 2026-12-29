package api

import "github.com/freddiehdxd/keel/ui"

// The Spanish sentence that goes with each error code, in neutral Latin
// American Spanish, addressing the reader as "tú". Every message takes the
// same values in the same order as its English one, and a test fails when
// the two catalogs differ.
//
// An access token is a "token de acceso" and a scope is a "permiso". The
// names a program must send letter for letter (Authorization, Bearer,
// Content-Type: application/json) are not translated.
func init() {
	ui.Register("es", map[string]string{
		"api.error.unauthorized":             "Se requiere un token de acceso válido. Envíalo en el encabezado Authorization, así: Bearer seguido del token.",
		"api.error.insufficient_scope":       "Este token no tiene permiso para hacer eso.",
		"api.error.insufficient_scope.named": "Este token no tiene permiso para hacer eso. Necesita el permiso %s.", // scope
		"api.error.rate_limited":             "Demasiadas solicitudes. Espera un momento e inténtalo de nuevo.",
		"api.error.unavailable":              "El servicio no está disponible temporalmente. Inténtalo de nuevo en breve.",
		"api.error.server":                   "Algo salió mal de nuestro lado. Inténtalo de nuevo en un momento.",
		"api.error.not_found":                "No hay nada en esta dirección.",
		"api.error.method_not_allowed":       "Esta dirección no acepta ese método.",
		"api.error.unsupported_media_type":   "Envía el cuerpo de la solicitud como JSON, con el encabezado Content-Type: application/json.",
		"api.error.too_large":                "El cuerpo de la solicitud es demasiado grande.",
		"api.error.bad_json":                 "El cuerpo de la solicitud debe ser un único valor JSON válido.",
		"api.error.unknown_field":            "El cuerpo de la solicitud tiene un campo que aquí no se acepta.",
		"api.error.unknown_field.named":      "El cuerpo de la solicitud tiene un campo que aquí no se acepta: %s.", // field name
		"api.error.invalid_field":            "El cuerpo de la solicitud tiene un valor del tipo incorrecto.",
		"api.error.invalid_field.named":      "El campo %s tiene un valor del tipo incorrecto.", // field name
		"api.error.bad_request":              "No se pudo entender la solicitud.",
		"api.error.forbidden":                "La solicitud fue rechazada.",
		"api.error.error":                    "La solicitud falló.",
		"api.error.bad_limit":                "El límite debe ser un número entero, de 1 o más.",
		"api.error.bad_cursor":               "El cursor no es uno que haya entregado esta lista.",
	})
}
