package storageweb

import "github.com/freddiehdxd/keel/ui"

// The Spanish text of the dropzone and of the answers of the upload
// endpoints, in neutral Latin American Spanish, addressing the visitor as
// "tú". Every message takes the same values as its English one, and a test
// fails when the two catalogs differ.
func init() {
	ui.Register("es", map[string]string{
		"upload.drop_one":   "Suelta un archivo aquí, o",
		"upload.drop_many":  "Suelta archivos aquí, o",
		"upload.choose_one": "Elige un archivo",
		"upload.choose":     "Elige archivos",
		"upload.hint_one":   "%s, hasta %s.",          // types, size
		"upload.hint_many":  "%s, hasta %s cada uno.", // types, size
		"upload.noscript":   "Para subir archivos se necesita JavaScript, que está desactivado en este navegador.",
		"upload.files":      "Archivos",
		"upload.pause":      "Pausar",
		"upload.resume":     "Reanudar",
		"upload.retry":      "Reintentar",
		"upload.remove":     "Quitar",
		"upload.or":         "o",

		// What a file's row says. {done} and {total} are sizes; {name} is
		// the file's name.
		"upload.state.queued":    "En espera",
		"upload.state.starting":  "Iniciando",
		"upload.state.uploading": "{done} de {total}",
		"upload.state.paused":    "En pausa en {done} de {total}",
		"upload.state.checking":  "Revisando el archivo",
		"upload.state.done":      "Subido",
		"upload.state.offline":   "Se perdió la conexión. Continuará cuando vuelvas a tener conexión.",
		"upload.state.failed":    "La subida no terminó. Inténtalo de nuevo.",

		// What the live region announces.
		"upload.say.started": "Subiendo {name}",
		"upload.say.done":    "{name} se subió",
		"upload.say.failed":  "No se pudo subir {name}",
		"upload.say.removed": "{name} se quitó",

		// Refusals. %s is the list of accepted types or the size limit.
		"upload.refused.kind":        "Aquí no se acepta este tipo de subida.",
		"upload.refused.empty":       "El archivo está vacío.",
		"upload.refused.too_large":   "El archivo es demasiado grande. El límite es %s.",
		"upload.refused.type":        "Ese tipo de archivo no se puede usar aquí. Elige %s.",
		"upload.refused.too_many":    "Aquí solo se pueden agregar %d archivo(s).",
		"upload.refused.not_allowed": "No puedes subir esto en este momento.",
		"upload.refused.gone":        "Esta cuenta ya no puede subir archivos.",
		"upload.refused.numbers":     "La subida salió mal. Inténtalo de nuevo.",
		"upload.refused.size":        "No llegó el archivo completo. Inténtalo de nuevo.",
		"upload.refused.lost":        "La subida se perdió antes de terminar. Inténtalo de nuevo.",
		"upload.refused.pixels":      "La imagen tiene demasiados píxeles. Elige una más pequeña.",
		"upload.refused.picture":     "No se pudo leer la imagen. Puede estar dañada.",
		"upload.refused.site":        "No se pudo aceptar el archivo.",

		// Errors of the endpoints.
		"upload.error.login":       "Inicia sesión para subir archivos.",
		"upload.error.bad_request": "No se pudo entender la solicitud.",
		"upload.error.not_found":   "Esa subida no existe.",
		"upload.error.rate":        "Se iniciaron demasiadas subidas. Inténtalo más tarde.",
		"upload.error.server":      "Algo salió mal de nuestro lado. Inténtalo de nuevo.",
	})
}
