// Package delivery sends one-time codes through external channels (SMTP e-mail, Twilio SMS and voice).
// Adapters implement ports.CodeSender. None of them logs the code or the destination.
package delivery

import (
	"fmt"

	"github.com/edutrak/backend/internal/identity/ports"
)

func subject(p ports.CodePurpose) string {
	if p == ports.PurposePhoneVerify {
		return "EDUTRAK: verificación de teléfono"
	}
	return "EDUTRAK: recuperación de contraseña"
}

func bodyText(p ports.CodePurpose, code string, minutes int) string {
	what := "recuperar tu contraseña"
	if p == ports.PurposePhoneVerify {
		what = "verificar tu teléfono"
	}
	return fmt.Sprintf("Tu código de EDUTRAK para %s es %s. Vence en %d minutos. Si no lo solicitaste, ignora este mensaje y no compartas el código con nadie.", what, code, minutes)
}
