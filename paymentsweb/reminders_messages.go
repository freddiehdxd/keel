package paymentsweb

import "github.com/freddiehdxd/keel/ui"

// The words of the reminder emails about access bought for a fixed time.
// %s is the plan's name first, then a date where there is one.
func init() {
	ui.Register(ui.DefaultLang, map[string]string{
		"pay.mail.remind.week.subject":  "Your %s access ends in a few days",
		"pay.mail.remind.week.body":     "Your %s access ends on %s. Renew before then and you lose nothing: the new period starts where this one ends.",
		"pay.mail.remind.day.subject":   "Your %s access ends tomorrow",
		"pay.mail.remind.day.body":      "Your %s access ends on %s. Renew now and you lose nothing: the new period starts where this one ends.",
		"pay.mail.remind.ended.subject": "Your %s access has ended",
		"pay.mail.remind.ended.body":    "Your %s access ended on %s. Your account and everything in it are still here. Renew whenever you like to pick up where you left off.",
		"pay.mail.remind.button":        "Renew",
		"pay.mail.remind.after":         "You are getting this email because you paid for a fixed period, which does not renew by itself. Nothing is charged unless you renew.",
	})
	ui.Register("es", map[string]string{
		"pay.mail.remind.week.subject":  "Tu acceso a %s termina en unos días",
		"pay.mail.remind.week.body":     "Tu acceso a %s termina el %s. Si renuevas antes, no pierdes nada: el nuevo periodo empieza donde termina este.",
		"pay.mail.remind.day.subject":   "Tu acceso a %s termina mañana",
		"pay.mail.remind.day.body":      "Tu acceso a %s termina el %s. Si renuevas ahora, no pierdes nada: el nuevo periodo empieza donde termina este.",
		"pay.mail.remind.ended.subject": "Tu acceso a %s terminó",
		"pay.mail.remind.ended.body":    "Tu acceso a %s terminó el %s. Tu cuenta y todo lo que hay en ella siguen aquí. Renueva cuando quieras para continuar donde lo dejaste.",
		"pay.mail.remind.button":        "Renovar",
		"pay.mail.remind.after":         "Recibes este correo porque pagaste por un periodo fijo, que no se renueva solo. No se cobra nada a menos que renueves.",
	})
}
