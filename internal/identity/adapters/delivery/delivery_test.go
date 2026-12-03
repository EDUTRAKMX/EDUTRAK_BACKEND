package delivery

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/edutrak/backend/internal/identity/ports"
)

// These tests exercise the request contract against a FAKE Twilio and a FAKE SMTP server. They prove the
// adapters build the documented requests; they do not prove that a real provider delivered anything.

func TestTwilioSMSRequestContract(t *testing.T) {
	var got struct {
		path, user, pass, ctype string
		form                    url.Values
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.path, got.ctype = r.URL.Path, r.Header.Get("Content-Type")
		got.user, got.pass, _ = r.BasicAuth()
		_ = r.ParseForm()
		got.form = r.PostForm
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"sid":"SM123","status":"queued"}`))
	}))
	defer srv.Close()
	s, err := NewTwilioSMS(TwilioConfig{AccountSID: "ACfake", AuthUser: "SKfake", AuthSecret: "secret", From: "+15005550006", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SendCode(context.Background(), "+525512345678", "12345678", ports.PurposePasswordRecovery); err != nil {
		t.Fatal(err)
	}
	if got.path != "/2010-04-01/Accounts/ACfake/Messages.json" || got.user != "SKfake" || got.pass != "secret" ||
		!strings.HasPrefix(got.ctype, "application/x-www-form-urlencoded") {
		t.Fatalf("request: %+v", got)
	}
	if got.form.Get("To") != "+525512345678" || got.form.Get("From") != "+15005550006" || !strings.Contains(got.form.Get("Body"), "12345678") {
		t.Fatalf("form: %v", got.form)
	}
}

func TestTwilioMessagingServiceReplacesFrom(t *testing.T) {
	var form url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		form = r.PostForm
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	s, _ := NewTwilioSMS(TwilioConfig{AccountSID: "ACfake", AuthUser: "ACfake", AuthSecret: "x", MessagingServiceSID: "MGfake", BaseURL: srv.URL})
	if err := s.SendCode(context.Background(), "+525512345678", "1", ports.PurposePhoneVerify); err != nil {
		t.Fatal(err)
	}
	if form.Get("MessagingServiceSid") != "MGfake" || form.Get("From") != "" {
		t.Fatalf("form: %v", form)
	}
}

func TestTwilioVoiceSendsInlineTwiML(t *testing.T) {
	var path string
	var form url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		_ = r.ParseForm()
		form = r.PostForm
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	v, err := NewTwilioVoice(TwilioConfig{AccountSID: "ACfake", AuthUser: "ACfake", AuthSecret: "x", From: "+15005550006", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if err := v.SendCode(context.Background(), "+525512345678", "12345678", ports.PurposePasswordRecovery); err != nil {
		t.Fatal(err)
	}
	tw := form.Get("Twiml")
	if path != "/2010-04-01/Accounts/ACfake/Calls.json" || !strings.HasPrefix(tw, "<Response><Say") || !strings.Contains(tw, "1, 2, 3, 4, 5, 6, 7, 8") || form.Get("Url") != "" {
		t.Fatalf("path=%s twiml=%s", path, tw)
	}
	if _, err := NewTwilioVoice(TwilioConfig{AccountSID: "AC", AuthUser: "AC", AuthSecret: "x", MessagingServiceSID: "MG"}); err == nil {
		t.Fatal("a call needs a sender number")
	}
}

func TestTwilioErrorsDoNotLeakDestinationOrCode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":21211,"message":"The 'To' number +525512345678 is not a valid phone number.","status":400}`))
	}))
	defer srv.Close()
	s, _ := NewTwilioSMS(TwilioConfig{AccountSID: "ACfake", AuthUser: "ACfake", AuthSecret: "x", From: "+1500", BaseURL: srv.URL})
	err := s.SendCode(context.Background(), "+525512345678", "87654321", ports.PurposePasswordRecovery)
	if err == nil || strings.Contains(err.Error(), "5512345678") || strings.Contains(err.Error(), "87654321") || !strings.Contains(err.Error(), "21211") {
		t.Fatalf("error must carry only status and provider code: %v", err)
	}
	if _, err := NewTwilioSMS(TwilioConfig{}); err == nil {
		t.Fatal("credentials are required")
	}
}

// fakeSMTP is a minimal plain SMTP server that records the message.
type fakeSMTP struct {
	ln   net.Listener
	mu   sync.Mutex
	data string
	rcpt string
}

func startFakeSMTP(t *testing.T) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{ln: ln}
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		rd := bufio.NewReader(c)
		w := func(s string) { _, _ = c.Write([]byte(s + "\r\n")) }
		w("220 fake ESMTP")
		inData := false
		var body strings.Builder
		for {
			line, err := rd.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			if inData {
				if line == "." {
					f.mu.Lock()
					f.data = body.String()
					f.mu.Unlock()
					inData = false
					w("250 queued")
					continue
				}
				body.WriteString(line + "\n")
				continue
			}
			switch cmd := strings.ToUpper(line); {
			case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
				w("250-fake")
				w("250 AUTH PLAIN")
			case strings.HasPrefix(cmd, "AUTH"):
				w("235 ok")
			case strings.HasPrefix(cmd, "MAIL"):
				w("250 ok")
			case strings.HasPrefix(cmd, "RCPT"):
				f.mu.Lock()
				f.rcpt = line
				f.mu.Unlock()
				w("250 ok")
			case cmd == "DATA":
				inData = true
				w("354 go")
			case cmd == "QUIT":
				w("221 bye")
				return
			default:
				w("250 ok")
			}
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return f
}

func TestSMTPSenderBuildsSafeMessage(t *testing.T) {
	f := startFakeSMTP(t)
	host, portStr, _ := net.SplitHostPort(f.ln.Addr().String())
	var port int
	for _, c := range portStr {
		port = port*10 + int(c-'0')
	}
	s, err := NewSMTPSender(SMTPConfig{Host: host, Port: port, From: "EDUTRAK <no-reply@example.edu.mx>", Username: "u", Password: "p", InsecureNoTLS: true, Timeout: 3 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SendCode(context.Background(), "20230001@uttcampus.edu.mx", "12345678", ports.PurposePasswordRecovery); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !strings.Contains(f.rcpt, "20230001@uttcampus.edu.mx") || !strings.Contains(f.data, "12345678") ||
		!strings.Contains(f.data, "Content-Type: text/plain; charset=UTF-8") || strings.Contains(f.data, "Bcc") {
		t.Fatalf("rcpt=%q data=%q", f.rcpt, f.data)
	}
}

func TestSMTPRejectsHeaderInjectionAndPlaintextByDefault(t *testing.T) {
	s, _ := NewSMTPSender(SMTPConfig{Host: "127.0.0.1", Port: 1, From: "no-reply@example.edu.mx", Timeout: time.Second})
	if err := s.SendCode(context.Background(), "a@b.mx\r\nBcc: evil@x.mx", "1", ports.PurposePasswordRecovery); err == nil || !strings.Contains(err.Error(), "invalid recipient") {
		t.Fatalf("header injection must be refused before connecting: %v", err)
	}
	// without InsecureNoTLS a server that does not offer STARTTLS is refused (no silent downgrade)
	f := startFakeSMTP(t)
	host, portStr, _ := net.SplitHostPort(f.ln.Addr().String())
	var port int
	for _, c := range portStr {
		port = port*10 + int(c-'0')
	}
	s2, _ := NewSMTPSender(SMTPConfig{Host: host, Port: port, From: "no-reply@example.edu.mx", Timeout: 2 * time.Second})
	if err := s2.SendCode(context.Background(), "20230001@uttcampus.edu.mx", "1", ports.PurposePasswordRecovery); err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("plaintext relay must be refused: %v", err)
	}
	if _, err := NewSMTPSender(SMTPConfig{Host: "h", Port: 25, From: "not an address"}); err == nil {
		t.Fatal("from must be valid")
	}
}
