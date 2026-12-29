package authweb

import "github.com/freddiehdxd/keel/ui"

// The Spanish text of the account screens and the account emails, in
// neutral Latin American Spanish, addressing the visitor as "tú". %s is the
// site's name unless the English catalog notes otherwise; every message
// takes the same values in the same order as its English one, and a test
// fails when the two catalogs differ.
//
// The word DELETE is not translated: it is the word the visitor must type,
// and the server compares it letter for letter.
//
// "Two-step login" is "inicio de sesión en dos pasos" everywhere, a recovery
// code is a "código de recuperación", and an authenticator app is an
// "aplicación de autenticación".
func init() {
	ui.Register("es", map[string]string{
		// Shared
		"auth.email":           "Correo electrónico",
		"auth.password":        "Contraseña",
		"auth.new_password":    "Contraseña nueva",
		"auth.password_hint":   "Al menos 10 caracteres. Unas cuantas palabras sin relación entre sí funcionan bien.",
		"auth.or":              "o",
		"auth.google":          "Continuar con Google",
		"auth.back_to_login":   "Volver a iniciar sesión",
		"auth.bot_failed":      "No se pudo comprobar que no eres un robot. Inténtalo de nuevo.",
		"auth.bot_unavailable": "No se pudo completar la comprobación de que no eres un robot. Inténtalo de nuevo en un minuto.",
		"auth.too_many":        "Demasiados intentos. Espera %s e inténtalo de nuevo.",
		"auth.invalid_email":   "Escribe un correo electrónico válido, como nombre@example.com.",
		"auth.weak_password":   "Esa contraseña no se puede usar: %s.",
		"auth.weak.short":      "usa al menos 10 caracteres",
		"auth.weak.long":       "usa como máximo 128 caracteres",
		"auth.weak.email":      "no puede ser tu correo electrónico",
		"auth.weak.common":     "es una de las contraseñas más usadas",
		"auth.weak.other":      "elige otra",

		// Sign up
		"auth.signup.title":       "Crea tu cuenta",
		"auth.signup.submit":      "Crear cuenta",
		"auth.signup.have":        "¿Ya tienes una cuenta?",
		"auth.signup.login":       "Inicia sesión",
		"auth.signup.sent.title":  "Revisa tu correo",
		"auth.signup.sent.body":   "Si esa dirección se puede usar para una cuenta nueva, le enviamos un enlace. Ábrelo para elegir una contraseña y terminar de crear tu cuenta. Funciona una sola vez y vence en 24 horas.",
		"auth.signup.sent.nomail": "¿No llegó el correo después de unos minutos? Revisa la carpeta de spam, o regístrate de nuevo para recibir otro enlace.",

		// Verify
		"auth.verify.title":  "Elige una contraseña",
		"auth.verify.body":   "Tu correo electrónico %s está confirmado. Elige una contraseña para terminar de crear tu cuenta.", // %s is the address
		"auth.verify.submit": "Crear cuenta",

		// Links that no longer work
		"auth.badlink.title": "Este enlace ya no funciona",
		"auth.badlink.body":  "Los enlaces de nuestros correos funcionan una sola vez y vencen. Este ya se usó, venció o no se copió completo.",
		"auth.badlink.again": "Empezar de nuevo",

		// Log in
		"auth.login.identifier":        "Nombre de usuario o correo electrónico",
		"auth.login.identifier_failed": "El nombre de usuario, el correo electrónico o la contraseña no son correctos.",
		"auth.login.title":             "Iniciar sesión",
		"auth.login.submit":            "Iniciar sesión",
		"auth.login.forgot":            "¿Olvidaste tu contraseña?",
		"auth.login.no_account":        "¿Aún no tienes cuenta?",
		"auth.login.signup":            "Crea una",
		"auth.login.just_signed":       "¿Acabas de registrarte? Abre primero el enlace que te enviamos por correo.",
		"auth.login.failed":            "El correo electrónico o la contraseña no son correctos.",
		"auth.login.suspended":         "Esta cuenta está suspendida. Escríbenos si crees que es un error.",

		// The second login step
		"auth.code.title":          "Escribe tu código",
		"auth.code.body":           "Abre tu aplicación de autenticación y escribe el código de 6 dígitos que muestra para %s.",
		"auth.code.label":          "Código de 6 dígitos",
		"auth.code.submit":         "Iniciar sesión",
		"auth.code.wrong":          "Ese código no es correcto. Los códigos cambian cada 30 segundos y cada uno funciona una sola vez: espera el siguiente e inténtalo de nuevo.",
		"auth.code.use_recovery":   "¿No tienes tu teléfono? Usa un código de recuperación",
		"auth.code.use_app":        "Usar un código de la aplicación",
		"auth.code.start_again":    "Empezar de nuevo",
		"auth.code.recovery.body":  "Escribe uno de los códigos de recuperación que guardaste cuando configuraste el inicio de sesión en dos pasos. Cada uno funciona una sola vez.",
		"auth.code.recovery.label": "Código de recuperación",
		"auth.code.recovery.wrong": "Ese código de recuperación no es correcto, o ya se usó.",

		// Notices shown after a redirect
		"auth.notice.verified":          "Tu cuenta está lista. Inicia sesión para continuar.",
		"auth.notice.reset":             "Tu contraseña se cambió. Inicia sesión con la nueva.",
		"auth.notice.google_failed":     "No se pudo iniciar sesión con Google. Inténtalo de nuevo.",
		"auth.notice.google_unverified": "Google no ha confirmado un correo electrónico para esa cuenta, así que no se puede usar para iniciar sesión aquí.",
		"auth.notice.google_existing":   "Ese correo electrónico ya tiene una cuenta aquí. Inicia sesión con su contraseña.",
		"auth.notice.logged_out":        "Cerraste sesión.",
		"auth.notice.deleted":           "Tu cuenta se eliminó.",
		"auth.notice.email_sent":        "Enviamos un enlace de confirmación a la dirección nueva. Tu correo cambiará cuando se use ese enlace.",
		"auth.notice.email_changed":     "Tu correo electrónico se cambió.",
		"auth.notice.password_changed":  "Tu contraseña se cambió. Se cerró la sesión en los demás dispositivos.",
		"auth.notice.session_ended":     "Esa sesión se cerró.",
		"auth.notice.others_ended":      "Se cerraron todas las demás sesiones.",
		"auth.notice.confirmed":         "Gracias, quedó confirmado. Haz tu cambio ahora.",
		"auth.notice.login_expired":     "Pasaron más de cinco minutos, así que por tu seguridad tienes que iniciar sesión de nuevo.",
		"auth.notice.twofactor_off":     "El inicio de sesión en dos pasos está desactivado. Se cerró la sesión en los demás dispositivos.",
		"auth.notice.twofactor_already": "El inicio de sesión en dos pasos ya está activado.",
		"auth.notice.acting":            "Eso no se puede hacer mientras se actúa en nombre de esta cuenta.",

		// Forgot and reset
		"auth.forgot.title":      "Restablece tu contraseña",
		"auth.forgot.body":       "Escribe tu correo electrónico y te enviaremos un enlace para elegir una contraseña nueva.",
		"auth.forgot.submit":     "Enviar enlace",
		"auth.forgot.sent.title": "Revisa tu correo",
		"auth.forgot.sent.body":  "Si esa dirección tiene una cuenta, ya va en camino un enlace para elegir una contraseña nueva. Funciona una sola vez y vence en una hora.",
		"auth.reset.title":       "Elige una contraseña nueva",
		"auth.reset.submit":      "Cambiar contraseña",

		// Account
		"auth.account.title":                   "Tu cuenta",
		"auth.account.logout":                  "Cerrar sesión",
		"auth.account.email.title":             "Correo electrónico",
		"auth.account.email.current":           "Inicias sesión como %s.", // %s is the address
		"auth.account.email.new":               "Correo electrónico nuevo",
		"auth.account.email.submit":            "Enviar enlace de confirmación",
		"auth.account.email.same":              "Ese ya es tu correo electrónico.",
		"auth.account.password.title":          "Contraseña",
		"auth.account.password.none":           "Esta cuenta inicia sesión con Google y no tiene contraseña. Puedes agregar una.",
		"auth.account.password.submit":         "Cambiar contraseña",
		"auth.account.password.add":            "Agregar contraseña",
		"auth.account.sessions.title":          "Dónde tienes la sesión abierta",
		"auth.account.sessions.current":        "Este dispositivo",
		"auth.account.sessions.last":           "Último uso: %s, desde %s", // time, IP
		"auth.account.sessions.end":            "Cerrar sesión",
		"auth.account.sessions.others":         "Cerrar sesión en todos los demás",
		"auth.account.sessions.support":        "Personal de soporte",
		"auth.account.sessions.confirm_end":    "¿Cerrar esta sesión? Ese dispositivo tendrá que iniciar sesión de nuevo.",
		"auth.account.sessions.confirm_others": "¿Cerrar sesión en todos los demás? Cada uno de los otros dispositivos tendrá que iniciar sesión de nuevo.",
		"auth.account.delete.title":            "Eliminar cuenta",
		"auth.account.delete.body":             "Esto elimina tu cuenta y sus datos de inmediato. No se puede deshacer.",
		"auth.account.delete.confirm":          "Escribe DELETE para confirmar",
		"auth.account.delete.submit":           "Eliminar mi cuenta",
		"auth.account.delete.mismatch":         "Escribe DELETE en mayúsculas para confirmar.",

		// Two-step login on the account page
		"auth.twofactor.title":             "Inicio de sesión en dos pasos",
		"auth.twofactor.off":               "Agrega un segundo paso al iniciar sesión: un código de una aplicación en tu teléfono. Aunque alguien averigüe tu contraseña, no podrá entrar.",
		"auth.twofactor.set_up":            "Configurar el inicio de sesión en dos pasos",
		"auth.twofactor.on":                "El inicio de sesión en dos pasos está activado. Al iniciar sesión se pide un código de tu aplicación de autenticación.",
		"auth.twofactor.recovery_left":     "Códigos de recuperación restantes: %d.",                                       // %d is a number
		"auth.twofactor.recovery_low":      "Códigos de recuperación restantes: %d. Genera nuevos antes de que se acaben.", // %d is a number
		"auth.twofactor.new_codes":         "Generar códigos de recuperación nuevos",
		"auth.twofactor.turn_off":          "Desactivar el inicio de sesión en dos pasos",
		"auth.twofactor.confirm_codes":     "¿Generar códigos de recuperación nuevos? Los que tienes ahora dejarán de funcionar.",
		"auth.twofactor.confirm_off":       "¿Desactivar el inicio de sesión en dos pasos? Bastará tu contraseña para iniciar sesión, y se cerrará la sesión en todos los demás dispositivos.",
		"auth.twofactor.back":              "Volver a tu cuenta",
		"auth.twofactor.unavailable.title": "El inicio de sesión en dos pasos no está disponible",
		"auth.twofactor.unavailable.body":  "Este sitio todavía no ha habilitado el inicio de sesión en dos pasos.",

		// Setting up two-step login
		"auth.twofactor.setup.title":    "Configura el inicio de sesión en dos pasos",
		"auth.twofactor.setup.body":     "Necesitas una aplicación de autenticación en tu teléfono, como Google Authenticator, Microsoft Authenticator, 1Password o Authy.",
		"auth.twofactor.setup.step1":    "1. Agrega esta cuenta a la aplicación",
		"auth.twofactor.setup.scan":     "En la aplicación, elige agregar una cuenta y escanea este código con la cámara del teléfono.",
		"auth.twofactor.setup.qr_label": "Código QR para escanear con tu aplicación de autenticación",
		"auth.twofactor.setup.manual":   "¿No puedes escanearlo? Escribe esta clave en la aplicación:",
		"auth.twofactor.setup.step2":    "2. Escribe el código que muestra la aplicación",
		"auth.twofactor.setup.submit":   "Activar el inicio de sesión en dos pasos",

		// Recovery codes, shown once
		"auth.recovery.title":      "Guarda tus códigos de recuperación",
		"auth.recovery.on":         "El inicio de sesión en dos pasos está activado. Se cerró la sesión en los demás dispositivos.",
		"auth.recovery.save_title": "Guarda estos códigos ahora",
		"auth.recovery.save_body":  "Se muestran solo esta vez y nunca más. Sin tu teléfono, son la única forma de entrar a tu cuenta.",
		"auth.recovery.body":       "Cada código funciona una sola vez, en lugar de un código de la aplicación. Guárdalos en un lugar seguro y lejos de tu teléfono: en un gestor de contraseñas, o impresos.",
		"auth.recovery.list_label": "Códigos de recuperación",
		"auth.recovery.done":       "Ya los guardé",

		// Confirm it's you
		"auth.confirm.title":       "Confirma que eres tú",
		"auth.confirm.body":        "Por tu seguridad, escribe tu contraseña para continuar.",
		"auth.confirm.body_google": "Por tu seguridad, continúa con Google para confirmar que eres tú.",
		"auth.confirm.submit":      "Continuar",
		"auth.confirm.failed":      "Esa contraseña no es correcta.",
		"auth.emailconfirm.title":  "Confirma tu correo nuevo",
		"auth.emailconfirm.body":   "Usa el botón para que este sea el correo electrónico de tu cuenta.",
		"auth.emailconfirm.submit": "Usar este correo electrónico",
		"auth.device.unknown":      "Navegador desconocido",
		"auth.device.on":           "%s en %s", // browser, system

		// Emails. %s is the site's name.
		"auth.mail.verify.subject":       "Confirma tu correo para %s",
		"auth.mail.verify.body":          "Abre este enlace para elegir una contraseña y terminar de crear tu cuenta de %s:",
		"auth.mail.verify.after":         "El enlace funciona una sola vez y vence en 24 horas. Si no te registraste, puedes ignorar este correo: no se crea ninguna cuenta a menos que se use el enlace.",
		"auth.mail.verify.button":        "Terminar de crear la cuenta",
		"auth.mail.exists.subject":       "Ya tienes una cuenta de %s",
		"auth.mail.exists.body":          "Alguien, probablemente tú, intentó registrarse en %s o cambiar una cuenta a este correo electrónico. Esta dirección ya tiene una cuenta, así que no se cambió nada.",
		"auth.mail.exists.login":         "Inicia sesión:",
		"auth.mail.exists.reset":         "¿Olvidaste la contraseña? Elige una nueva:",
		"auth.mail.exists.button":        "Iniciar sesión",
		"auth.mail.reset.subject":        "Restablece tu contraseña de %s",
		"auth.mail.reset.body":           "Abre este enlace para elegir una contraseña nueva para tu cuenta de %s:",
		"auth.mail.reset.after":          "El enlace funciona una sola vez y vence en una hora. Si no lo pediste, puedes ignorar este correo: tu contraseña sigue siendo la misma.",
		"auth.mail.reset.button":         "Elegir una contraseña nueva",
		"auth.mail.changed.subject":      "Se cambió tu contraseña de %s",
		"auth.mail.changed.body":         "La contraseña de tu cuenta de %s se acaba de cambiar, y se cerró la sesión en los demás dispositivos.",
		"auth.mail.changed.after":        "Si no fuiste tú, elige una contraseña nueva ahora:",
		"auth.mail.changed.button":       "Restablecer contraseña",
		"auth.mail.newlogin.subject":     "Nuevo inicio de sesión en tu cuenta de %s",
		"auth.mail.newlogin.body":        "Se acaba de iniciar sesión en tu cuenta de %s desde un navegador que no habíamos visto antes.",
		"auth.mail.newlogin.when":        "Cuándo: %s",
		"auth.mail.newlogin.where":       "Desde: %s",
		"auth.mail.newlogin.browser":     "Navegador: %s",
		"auth.mail.newlogin.after":       "Si fuiste tú, no tienes que hacer nada. Si no, elige una contraseña nueva ahora, lo que también cierra la sesión de ese navegador:",
		"auth.mail.newlogin.button":      "Restablecer contraseña",
		"auth.mail.emailconfirm.subject": "Confirma tu correo nuevo para %s",
		"auth.mail.emailconfirm.body":    "Abre este enlace para que este sea el correo electrónico de tu cuenta de %s:",
		"auth.mail.emailconfirm.after":   "El enlace funciona una sola vez y vence en una hora. Si no lo pediste, puedes ignorar este correo.",
		"auth.mail.emailconfirm.button":  "Usar este correo electrónico",
		"auth.mail.emailchanged.subject": "Se cambió el correo de tu cuenta de %s",
		"auth.mail.emailchanged.body":    "El correo electrónico de tu cuenta de %s se acaba de cambiar por otro. Esta dirección ya no sirve para iniciar sesión en ella.",
		"auth.mail.emailchanged.after":   "Si no fuiste tú, escríbenos de inmediato.",

		"auth.mail.googlelinked.subject": "Una cuenta de Google ya puede iniciar sesión en tu cuenta de %s",
		"auth.mail.googlelinked.body":    "Se acaba de usar una cuenta de Google con este correo electrónico para iniciar sesión en tu cuenta de %s, y ahora está vinculada a ella.",
		"auth.mail.googlelinked.after":   "Si fuiste tú, no tienes que hacer nada. Si no, elige una contraseña nueva ahora y escríbenos:",
		"auth.mail.googlelinked.button":  "Restablecer contraseña",

		"auth.mail.twofactor_on.subject":  "El inicio de sesión en dos pasos ya está activado en tu cuenta de %s",
		"auth.mail.twofactor_on.body":     "Se acaba de activar el inicio de sesión en dos pasos en tu cuenta de %s. Ahora, para iniciar sesión se necesita un código de tu aplicación de autenticación, además de tu contraseña o Google.",
		"auth.mail.twofactor_on.after":    "Si no fuiste tú, escríbenos de inmediato: otra persona entró a tu cuenta.",
		"auth.mail.twofactor_off.subject": "Se desactivó el inicio de sesión en dos pasos en tu cuenta de %s",
		"auth.mail.twofactor_off.body":    "Se acaba de desactivar el inicio de sesión en dos pasos en tu cuenta de %s. Al iniciar sesión ya no se pide un código.",
		"auth.mail.twofactor_off.after":   "Si fuiste tú, o nos pediste que lo hiciéramos, no tienes que hacer nada. Si no, elige una contraseña nueva ahora y luego vuelve a activar el inicio de sesión en dos pasos:",
		"auth.mail.twofactor_off.button":  "Restablecer contraseña",
		"auth.mail.recovery_new.subject":  "Códigos de recuperación nuevos para tu cuenta de %s",
		"auth.mail.recovery_new.body":     "Se acaban de generar códigos de recuperación nuevos para tu cuenta de %s. Los anteriores ya no funcionan.",
		"auth.mail.recovery_new.after":    "Si no fuiste tú, elige una contraseña nueva ahora y luego vuelve a generar códigos de recuperación:",
		"auth.mail.recovery_new.button":   "Restablecer contraseña",
		"auth.mail.recovery_used.subject": "Se usó un código de recuperación para iniciar sesión en tu cuenta de %s",
		"auth.mail.recovery_used.body":    "Se acaba de usar un código de recuperación para iniciar sesión en tu cuenta de %s, en lugar de un código de tu aplicación de autenticación.",
		"auth.mail.recovery_used.left":    "Códigos de recuperación que te quedan: %d. Puedes generar nuevos en la página de tu cuenta.", // %d is a number
		"auth.mail.recovery_used.after":   "Si no fuiste tú, elige una contraseña nueva ahora y luego genera códigos de recuperación nuevos:",
		"auth.mail.recovery_used.button":  "Restablecer contraseña",
	})
}
