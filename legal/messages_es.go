package legal

import "github.com/freddiehdxd/keel/ui"

// The Spanish text of the consent banner, in neutral Latin American
// Spanish, addressing the visitor as "tú".
func init() {
	ui.Register("es", map[string]string{
		"legal.consent.title":          "Cookies",
		"legal.consent.body":           "Usamos las cookies que este sitio necesita para funcionar. Con tu permiso también usamos otras opcionales. Puedes cambiar tu elección cuando quieras.",
		"legal.consent.policy":         "Leer la política de cookies",
		"legal.consent.necessary_only": "Solo las necesarias",
		"legal.consent.accept_all":     "Aceptar todas",
		"legal.consent.choose":         "Elegir",
		"legal.consent.save":           "Guardar elección",
		"legal.consent.options":        "Cookies opcionales",
		"legal.consent.settings":       "Configuración de cookies",
		"legal.consent.saved":          "Se guardó tu elección de cookies.",

		"legal.consent.necessary.name":        "Necesarias",
		"legal.consent.necessary.description": "Hacen falta para que el sitio funcione: iniciar sesión, seguridad y recordar esta elección. Siempre activas.",

		"legal.category.analytics.name":          "Analíticas",
		"legal.category.analytics.description":   "Nos ayudan a entender cómo se usa el sitio para poder mejorarlo.",
		"legal.category.marketing.name":          "Marketing",
		"legal.category.marketing.description":   "Se usan para mostrarte publicidad acorde a tus intereses y medir sus resultados.",
		"legal.category.preferences.name":        "Preferencias",
		"legal.category.preferences.description": "Recuerdan cosas que eliges y sin las cuales el sitio podría funcionar.",

		"legal.updated": "Última actualización: {date}",
	})
}
