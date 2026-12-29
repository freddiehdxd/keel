package apiweb

import "github.com/freddiehdxd/keel/ui"

// The Spanish text of the token page, in neutral Latin American Spanish,
// addressing the visitor as "tú". Every message takes the same values in the
// same order as its English one, and a test fails when the two catalogs
// differ.
//
// An access token is a "token de acceso", a scope is a "permiso", and to
// revoke is "revocar".
func init() {
	ui.Register("es", map[string]string{
		"api.tokens.title": "Tokens de acceso",
		"api.tokens.lead":  "Un token permite que un script o una aplicación use tu cuenta sin tu contraseña. Cualquiera que tenga un token puede hacer lo que ese token permite, así que cuídalo igual que una contraseña.",
		"api.tokens.back":  "Volver a tu cuenta",

		// The box that shows a new token, once.
		"api.tokens.new.title":  "Tu token nuevo",
		"api.tokens.new.body":   "Este es el token para %s. Cópialo ahora y guárdalo en un lugar seguro. No se volverá a mostrar.", // the token's name
		"api.tokens.new.label":  "Token",
		"api.tokens.new.copy":   "Copiar",
		"api.tokens.new.copied": "Copiado",
		"api.tokens.new.manual": "Presiona Ctrl+C o Cmd+C",

		// The list.
		"api.tokens.list.caption":       "Tus tokens de acceso",
		"api.tokens.list.name":          "Nombre",
		"api.tokens.list.token":         "Token",
		"api.tokens.list.scopes":        "Permisos",
		"api.tokens.list.created":       "Creado",
		"api.tokens.list.last_used":     "Último uso",
		"api.tokens.list.expires":       "Vence",
		"api.tokens.list.actions":       "Acciones",
		"api.tokens.list.no_scopes":     "Ninguno adicional",
		"api.tokens.list.never_used":    "Aún sin usar",
		"api.tokens.list.never_expires": "Nunca",
		"api.tokens.list.expired":       "Vencido",
		"api.tokens.list.empty.title":   "Aún no hay tokens",
		"api.tokens.list.empty.body":    "Crea uno abajo para usar tu cuenta desde un script o una aplicación.",

		"api.tokens.revoke":             "Revocar",
		"api.tokens.revoke.confirm":     "¿Revocar el token %s? Todo lo que lo use dejará de funcionar de inmediato.", // the token's name
		"api.tokens.revoke_all":         "Revocar todos los tokens",
		"api.tokens.revoke_all.confirm": "¿Revocar todos los tokens? Todo lo que use alguno dejará de funcionar de inmediato.",

		// The form.
		"api.tokens.create.title":     "Crear un token",
		"api.tokens.create.name":      "Nombre",
		"api.tokens.create.name_hint": "Para qué es el token, por ejemplo Script de respaldo.",
		"api.tokens.create.scopes":    "Qué puede hacer",
		"api.tokens.create.scope":     "%s (%s)", // the scope's description, its name
		"api.tokens.create.expires":   "Vence",
		"api.tokens.create.days_30":   "En 30 días",
		"api.tokens.create.days_90":   "En 90 días",
		"api.tokens.create.days_365":  "En 1 año",
		"api.tokens.create.never":     "Nunca",
		"api.tokens.create.submit":    "Crear token",
		"api.tokens.confirm.body":     "Para crear un token, primero confirma que eres tú.",
		"api.tokens.confirm.link":     "Confirma que eres tú",

		"api.tokens.error.name":     "Ponle al token un nombre de hasta 80 caracteres.",
		"api.tokens.error.expires":  "Elige uno de los plazos de vencimiento de la lista.",
		"api.tokens.error.too_many": "Ya tienes todos los tokens que puede tener una cuenta. Revoca uno que ya no uses e inténtalo de nuevo.",
		"api.tokens.error.rate":     "Creaste demasiados tokens en poco tiempo. Espera un rato e inténtalo de nuevo.",
		"api.tokens.error.other":    "No se pudo crear el token. Revisa el formulario e inténtalo de nuevo.",

		"api.tokens.notice.revoked":     "El token se revocó.",
		"api.tokens.notice.revoked_all": "Se revocaron todos tus tokens.",
		"api.tokens.notice.gone":        "Ese token ya no existe.",
	})
}
