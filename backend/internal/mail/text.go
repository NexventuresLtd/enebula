package mail

import "fmt"

// Languages the e-mails are written in.
func Lang(tag string) string {
	switch {
	case len(tag) >= 2 && (tag[:2] == "fr" || tag[:2] == "rw"):
		return tag[:2]
	}
	return "en"
}

var texts = map[string]map[string]string{
	"en": {
		"footer":          "You receive this because of your Enebula Charge account. Questions: info@enebularw.com",
		"login.subject":   "Your Enebula Charge sign-in code",
		"login.heading":   "Sign-in code",
		"reset.subject":   "Reset your Enebula Charge password",
		"reset.heading":   "Password reset code",
		"link.subject":    "Confirm your e-mail for Enebula Charge",
		"link.heading":    "Confirm your e-mail",
		"code.expires":    "Enter this code in the app. It expires in %d minutes. Never share it.",
		"code.ignore":     "If you did not ask for it, you can ignore this e-mail.",
		"open":            "Open Enebula Charge",
		"changed.subject": "Your password was changed",
		"changed.line":    "The password of your account was just changed. If it was not you, reset it now and contact us.",
		"passkey.subject": "A passkey was added to your account",
		"passkey.line":    "A new passkey can now sign in to your account. If it was not you, remove it from your account and change your password.",
	},
	"fr": {
		"footer":          "Vous recevez ce message en raison de votre compte Enebula Charge. Questions : info@enebularw.com",
		"login.subject":   "Votre code de connexion Enebula Charge",
		"login.heading":   "Code de connexion",
		"reset.subject":   "Réinitialisez votre mot de passe Enebula Charge",
		"reset.heading":   "Code de réinitialisation",
		"link.subject":    "Confirmez votre e-mail pour Enebula Charge",
		"link.heading":    "Confirmez votre e-mail",
		"code.expires":    "Saisissez ce code dans l'application. Il expire dans %d minutes. Ne le partagez jamais.",
		"code.ignore":     "Si vous ne l'avez pas demandé, ignorez ce message.",
		"open":            "Ouvrir Enebula Charge",
		"changed.subject": "Votre mot de passe a été modifié",
		"changed.line":    "Le mot de passe de votre compte vient d'être modifié. Si ce n'était pas vous, réinitialisez-le et contactez-nous.",
		"passkey.subject": "Une clé d'accès a été ajoutée à votre compte",
		"passkey.line":    "Une nouvelle clé d'accès permet de se connecter à votre compte. Si ce n'était pas vous, supprimez-la et changez votre mot de passe.",
	},
	"rw": {
		"footer":          "Wakiriye iyi imeyili kubera konti yawe ya Enebula Charge. Ibibazo: info@enebularw.com",
		"login.subject":   "Kode yawe yo kwinjira muri Enebula Charge",
		"login.heading":   "Kode yo kwinjira",
		"reset.subject":   "Hindura ijambobanga ryawe rya Enebula Charge",
		"reset.heading":   "Kode yo guhindura ijambobanga",
		"link.subject":    "Emeza imeyili yawe kuri Enebula Charge",
		"link.heading":    "Emeza imeyili yawe",
		"code.expires":    "Andika iyi kode muri porogaramu. Irangira mu minota %d. Ntuyisangize undi muntu.",
		"code.ignore":     "Niba atari wowe wayisabye, irengagize iyi imeyili.",
		"open":            "Fungura Enebula Charge",
		"changed.subject": "Ijambobanga ryawe ryahinduwe",
		"changed.line":    "Ijambobanga rya konti yawe rimaze guhindurwa. Niba atari wowe, rihindure ubu kandi utwandikire.",
		"passkey.subject": "Passkey yongewe kuri konti yawe",
		"passkey.line":    "Passkey nshya ubu ishobora kwinjira muri konti yawe. Niba atari wowe, yikureho uhindure ijambobanga.",
	},
}

func t(lang, key string) string { return texts[Lang(lang)][key] }

// Code is the message carrying a one-time code. purpose is login, reset or link.
func Code(to, lang, purpose, code string, minutes int) Message {
	return Message{
		To: to, Subject: t(lang, purpose+".subject"), Heading: t(lang, purpose+".heading"),
		Lines: []string{fmt.Sprintf(t(lang, "code.expires"), minutes), t(lang, "code.ignore")},
		Code:  code, Footer: t(lang, "footer"),
	}
}

// Security is a notice about a change to the account: kind is changed or passkey.
func Security(to, lang, kind, url string) Message {
	return Message{
		To: to, Subject: t(lang, kind+".subject"), Heading: t(lang, kind+".subject"),
		Lines: []string{t(lang, kind+".line")}, Button: t(lang, "open"), URL: url, Footer: t(lang, "footer"),
	}
}
