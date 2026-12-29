package paymentsweb

import "github.com/freddiehdxd/keel/ui"

// The Spanish text of the pricing cards, the billing page, the pages around
// a checkout and the receipt email, in neutral Latin American Spanish,
// addressing the visitor as "tú". Every message takes the same values in the
// same order as its English one, and a test fails when the two catalogs
// differ.
//
// A plan is a "plan", a subscription is a "suscripción", billing is
// "facturación", a payment is a "pago", a receipt is a "recibo", a refund is
// a "reembolso", and the payment provider is the "proveedor de pagos".
// "Manage billing" is "Administrar facturación" everywhere, also where a
// sentence names the button.
//
// A price is written as an amount and what follows it, such as "$9.00 al
// mes", "$9.00 por 30 días" or "$25.00 una sola vez", so the words after the
// amount have to read well there.
func init() {
	ui.Register("es", map[string]string{
		// Prices. %s is an amount of money, or a length of time.
		"pay.free":         "Gratis",
		"pay.per.month":    "al mes",
		"pay.per.year":     "al año",
		"pay.per.period":   "por %s",
		"pay.per.once":     "una sola vez",
		"pay.period.days":  "%d días",
		"pay.period.day":   "1 día",
		"pay.period.hours": "%d horas",
		"pay.period.hour":  "1 hora",

		// The pricing cards.
		"pay.pricing.switch":      "Periodo de facturación",
		"pay.pricing.monthly":     "Mensual",
		"pay.pricing.yearly":      "Anual",
		"pay.pricing.current":     "Tu plan",
		"pay.pricing.includes":    "Lo que obtienes",
		"pay.pricing.or":          "O %s %s",
		"pay.pricing.unavailable": "No está a la venta por ahora.",
		"pay.buy.subscribe":       "Suscribirme",
		"pay.buy.once":            "Comprar",
		"pay.buy.login":           "Inicia sesión para comprar",
		"pay.buy.manage":          "Administrar facturación",

		// What a provider's button says when a price can be paid for in
		// more than one way.
		"pay.provider.stripe": "Pagar con tarjeta",
		"pay.provider.other":  "Pagar con %s",

		// The billing page.
		"pay.billing.title":         "Facturación",
		"pay.billing.lead":          "Tu plan, cómo se paga y tus recibos.",
		"pay.billing.plan":          "Tu plan",
		"pay.billing.none.title":    "No tienes un plan de pago",
		"pay.billing.none.body":     "Elige un plan para empezar.",
		"pay.billing.none.action":   "Ver los planes",
		"pay.billing.renews":        "Se renueva el %s por %s.",       // date, price
		"pay.billing.ends":          "Termina el %s. No se renovará.", // date
		"pay.billing.past_due":      "El último pago no se pudo procesar. Actualiza tu método de pago para conservar tu plan. Sin un pago, termina el %s.",
		"pay.billing.lapsed":        "Tu plan se detuvo porque el último pago no se pudo procesar. Actualiza tu método de pago y se reactivará.",
		"pay.billing.until":         "Pagado hasta el %s.",
		"pay.billing.forever":       "Se pagó una sola vez. No vence.",
		"pay.billing.granted":       "Te lo dimos nosotros. No hay nada que pagar.",
		"pay.billing.granted_until": "Te lo dimos nosotros hasta el %s. No hay nada que pagar.",
		"pay.billing.manage":        "Administrar facturación",
		"pay.billing.renew":         "Renovar por %s", // price
		"pay.billing.includes":      "Qué incluye",
		"pay.status.active":         "Activo",
		"pay.status.past_due":       "Pago fallido",
		"pay.status.ending":         "Por terminar",
		"pay.status.prepaid":        "Pagado",
		"pay.status.forever":        "Tuyo para siempre",
		"pay.status.granted":        "Otorgado",

		// The payment history.
		"pay.history.title":         "Pagos",
		"pay.history.caption":       "Tus pagos, los más recientes primero",
		"pay.history.date":          "Fecha",
		"pay.history.what":          "Concepto",
		"pay.history.amount":        "Monto",
		"pay.history.status":        "Estado",
		"pay.history.other":         "Pago",
		"pay.history.none.title":    "Aún no hay pagos",
		"pay.history.none.body":     "Tus recibos aparecerán aquí.",
		"pay.payment.pending":       "Pendiente",
		"pay.payment.paid":          "Pagado",
		"pay.payment.failed":        "Fallido",
		"pay.payment.refunded":      "Reembolsado",
		"pay.payment.part_refunded": "Reembolsado en parte",
		"pay.payment.expired":       "Vencido",

		// Leaving for the provider's page.
		"pay.leave.title":        "Te llevamos a la página de pago",
		"pay.leave.body":         "Pagas en la página de nuestro proveedor de pagos y después vuelves aquí. Si no pasa nada, usa el botón.",
		"pay.leave.portal.title": "Te llevamos a tu configuración de facturación",
		"pay.leave.portal.body":  "Tu tarjeta, tus facturas y tu suscripción se guardan en la página de nuestro proveedor de pagos. Si no pasa nada, usa el botón.",
		"pay.leave.action":       "Continuar",

		// Coming back from a checkout.
		"pay.done.title":         "Pago recibido",
		"pay.done.body":          "Gracias. Ahora tienes %s.", // plan
		"pay.done.action":        "Ir a facturación",
		"pay.done.waiting.title": "Confirmando tu pago",
		"pay.done.waiting.body":  "Estamos esperando a que el proveedor de pagos lo confirme. Suele tardar unos segundos, y esta página vuelve a comprobarlo sola.",
		"pay.done.waiting.again": "Comprobar ahora",
		"pay.done.late.title":    "Seguimos esperando la confirmación",
		"pay.done.late.body":     "El proveedor de pagos todavía no ha confirmado el pago. Eso puede tardar unos minutos. No tienes que hacer nada más: tu plan empieza en cuanto lo confirme, y te llegará un recibo por correo.",

		// One-time messages.
		"pay.notice.subscribed":  "Ya tienes una suscripción. Para cambiarla o cancelarla, usa Administrar facturación.",
		"pay.notice.owned":       "Esto ya es tuyo. No hay nada más que pagar.",
		"pay.notice.nothing":     "Todavía no hay nada que administrar. Aparecerá aquí después de tu primer pago.",
		"pay.notice.unavailable": "No se pudo abrir la página de pago. No se cobró nada. Inténtalo de nuevo en un momento.",

		// The receipt email. %s in the subject is the site's name.
		"pay.mail.receipt.subject":    "Tu recibo de %s",
		"pay.mail.receipt.body":       "Gracias. Recibimos tu pago de %s por %s.", // amount, plan
		"pay.mail.receipt.body_plain": "Gracias. Recibimos tu pago de %s.",
		"pay.mail.receipt.date":       "Fecha: %s",
		"pay.mail.receipt.reference":  "Referencia: %s",
		"pay.mail.receipt.button":     "Ver tu página de facturación",
		"pay.mail.receipt.after":      "Todos tus pagos aparecen en tu página de facturación. Si no hiciste este pago, responde a este correo.",
	})
}
