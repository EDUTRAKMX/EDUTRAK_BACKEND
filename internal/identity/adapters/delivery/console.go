package delivery

import (
	"context"
	"log/slog"

	"github.com/edutrak/backend/internal/identity/ports"
)

// ConsoleSender writes the code to the log INSTEAD of delivering it. It exists so a developer can walk
// through the recovery flow locally without any provider. config.Load refuses it when APP_ENV=production.
type ConsoleSender struct {
	Log    *slog.Logger
	Method string
}

func (c ConsoleSender) SendCode(_ context.Context, to, code string, p ports.CodePurpose) error {
	c.Log.Warn("DEV ONLY: code not delivered, printed instead", "method", c.Method, "purpose", string(p), "to", to, "code", code)
	return nil
}
