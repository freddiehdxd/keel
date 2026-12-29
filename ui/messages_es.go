package ui

// The Spanish text of everything Keel's components say by themselves, in
// neutral Latin American Spanish, addressing the visitor as "tú". A test
// fails when a key exists in English and not here, or the other way round.
func init() {
	Register("es", map[string]string{
		"ui.turnstile.noscript": "Este formulario está protegido contra registros automáticos y necesita JavaScript. Activa JavaScript y vuelve a cargar la página.",
		"ui.required":           "obligatorio",

		"ui.dismiss":        "Cerrar",
		"ui.close":          "Cerrar",
		"ui.notifications":  "Notificaciones",
		"ui.confirm.cancel": "Cancelar",
		"ui.confirm.accept": "Continuar",

		"ui.nav.main":        "Principal",
		"ui.nav.menu":        "Menú",
		"ui.skip":            "Ir al contenido",
		"ui.breadcrumb":      "Ruta de navegación",
		"ui.pagination":      "Paginación",
		"ui.pagination.prev": "Anterior",
		"ui.pagination.next": "Siguiente",
		"ui.pagination.of":   "Página %d de %d",
		"ui.theme":           "Tema",
		"ui.theme.system":    "Igual que el sistema",
		"ui.theme.light":     "Claro",
		"ui.theme.dark":      "Oscuro",

		"ui.error.home":        "Volver a la página de inicio",
		"ui.error.400.title":   "Eso no funcionó",
		"ui.error.400.body":    "No se pudo entender la solicitud. Vuelve atrás e inténtalo de nuevo.",
		"ui.error.403.title":   "Sin acceso",
		"ui.error.403.body":    "No tienes acceso a esta página, o la solicitud fue rechazada.",
		"ui.error.404.title":   "Página no encontrada",
		"ui.error.404.body":    "Esta página no existe o cambió de lugar.",
		"ui.error.405.title":   "No disponible aquí",
		"ui.error.405.body":    "Esa acción no está disponible en esta página.",
		"ui.error.421.title":   "Dirección equivocada",
		"ui.error.421.body":    "Este servidor no atiende esa dirección.",
		"ui.error.429.title":   "Demasiadas solicitudes",
		"ui.error.429.body":    "Hiciste demasiadas solicitudes. Espera un momento e inténtalo de nuevo.",
		"ui.error.500.title":   "Algo salió mal",
		"ui.error.500.body":    "El problema es de nuestro lado. Inténtalo de nuevo en un momento.",
		"ui.error.503.title":   "No disponible por el momento",
		"ui.error.503.body":    "El servicio no está disponible por el momento. Inténtalo de nuevo en breve.",
		"ui.error.other.title": "La solicitud falló",
		"ui.error.other.body":  "Algo detuvo esta solicitud. Vuelve atrás e inténtalo de nuevo.",
		"ui.error.network":     "No se pudo conectar con el servidor. Revisa tu conexión y vuelve a intentarlo.",
	})
}
