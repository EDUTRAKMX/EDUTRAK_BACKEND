package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/edutrak/backend/internal/identity/ports"
)

// TwilioConfig holds the provider credentials. AuthUser is the Account SID or an API key SID and AuthSecret
// the matching token/secret (HTTP Basic). BaseURL is overridable so tests can point at a fake server.
type TwilioConfig struct {
	AccountSID, AuthUser, AuthSecret string
	From                             string // a Twilio number in E.164
	MessagingServiceSID              string // optional alternative to From for SMS
	BaseURL                          string // default https://api.twilio.com
	Client                           *http.Client
}

type twilioBase struct{ cfg TwilioConfig }

func newTwilioBase(cfg TwilioConfig) (twilioBase, error) {
	if cfg.AccountSID == "" || cfg.AuthUser == "" || cfg.AuthSecret == "" {
		return twilioBase{}, errors.New("twilio: account SID and credentials are required")
	}
	if cfg.From == "" && cfg.MessagingServiceSID == "" {
		return twilioBase{}, errors.New("twilio: a sender number (or messaging service) is required")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://api.twilio.com"
	}
	if cfg.Client == nil {
		cfg.Client = &http.Client{Timeout: 15 * time.Second}
	}
	return twilioBase{cfg: cfg}, nil
}

func (t twilioBase) post(ctx context.Context, resource string, form url.Values) error {
	u := fmt.Sprintf("%s/2010-04-01/Accounts/%s/%s.json", strings.TrimRight(t.cfg.BaseURL, "/"), url.PathEscape(t.cfg.AccountSID), resource)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.SetBasicAuth(t.cfg.AuthUser, t.cfg.AuthSecret)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := t.cfg.Client.Do(req)
	if err != nil {
		return errors.New("twilio: request failed")
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode/100 == 2 {
		return nil
	}
	// Only the provider's numeric code and HTTP status are reported: the body may echo the destination.
	var e struct {
		Code int `json:"code"`
	}
	_ = json.Unmarshal(body, &e)
	return fmt.Errorf("twilio: http %d (provider code %d)", resp.StatusCode, e.Code)
}

// TwilioSMS sends the code as a text message.
type TwilioSMS struct{ twilioBase }

func NewTwilioSMS(cfg TwilioConfig) (*TwilioSMS, error) {
	b, err := newTwilioBase(cfg)
	return &TwilioSMS{b}, err
}

func (t *TwilioSMS) SendCode(ctx context.Context, to, code string, purpose ports.CodePurpose) error {
	f := url.Values{"To": {to}, "Body": {bodyText(purpose, code, 10)}}
	if t.cfg.MessagingServiceSID != "" {
		f.Set("MessagingServiceSid", t.cfg.MessagingServiceSID)
	} else {
		f.Set("From", t.cfg.From)
	}
	return t.post(ctx, "Messages", f)
}

// TwilioVoice places a call that reads the code digit by digit (inline TwiML, no public callback URL).
type TwilioVoice struct{ twilioBase }

func NewTwilioVoice(cfg TwilioConfig) (*TwilioVoice, error) {
	if cfg.From == "" {
		return nil, errors.New("twilio: voice calls need a sender number")
	}
	b, err := newTwilioBase(cfg)
	return &TwilioVoice{b}, err
}

func (t *TwilioVoice) SendCode(ctx context.Context, to, code string, _ ports.CodePurpose) error {
	spaced := strings.Join(strings.Split(code, ""), ", ")
	say := "Este es un mensaje de EDUTRAK. Tu código de verificación es: " + spaced + ". Repito: " + spaced + ". No compartas este código."
	twiml := `<Response><Say language="es-MX">` + html.EscapeString(say) + `</Say></Response>`
	return t.post(ctx, "Calls", url.Values{"To": {to}, "From": {t.cfg.From}, "Twiml": {twiml}})
}
