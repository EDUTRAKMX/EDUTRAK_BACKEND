package application

import (
	"context"
	"encoding/base32"
	"sync"
	"testing"
	"time"

	"github.com/edutrak/backend/internal/identity/adapters/security"
	"github.com/edutrak/backend/internal/identity/domain"
	"github.com/edutrak/backend/internal/identity/ports"
	"github.com/google/uuid"
)

type fakeMFA struct {
	mu         sync.Mutex
	byUser     map[uuid.UUID]*domain.MFA
	backup     map[uuid.UUID]map[string]bool // hash -> used
	challenges map[uuid.UUID]*domain.MFAChallenge
}

func newFakeMFA() *fakeMFA {
	return &fakeMFA{byUser: map[uuid.UUID]*domain.MFA{}, backup: map[uuid.UUID]map[string]bool{}, challenges: map[uuid.UUID]*domain.MFAChallenge{}}
}

func (f *fakeMFA) Get(_ context.Context, id uuid.UUID) (*domain.MFA, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if m, ok := f.byUser[id]; ok {
		c := *m
		return &c, nil
	}
	return nil, nil
}
func (f *fakeMFA) SavePending(_ context.Context, id uuid.UUID, enc []byte, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if m, ok := f.byUser[id]; ok && m.Enabled() {
		return domain.ErrMFAAlreadyEnabled
	}
	f.byUser[id] = &domain.MFA{UserID: id, SecretEnc: enc}
	return nil
}
func (f *fakeMFA) Confirm(_ context.Context, id uuid.UUID, step int64, now time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := f.byUser[id]
	if m == nil || m.Enabled() {
		return domain.ErrMFANotPending
	}
	m.ConfirmedAt, m.LastUsedStep = &now, step
	return nil
}
func (f *fakeMFA) Delete(_ context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.byUser, id)
	delete(f.backup, id)
	return nil
}
func (f *fakeMFA) AdvanceStep(_ context.Context, id uuid.UUID, step int64) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := f.byUser[id]
	if m == nil || !m.Enabled() || m.LastUsedStep >= step {
		return false, nil
	}
	m.LastUsedStep = step
	return true, nil
}
func (f *fakeMFA) ReplaceBackupCodes(_ context.Context, id uuid.UUID, hashes []string, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.backup[id] = map[string]bool{}
	for _, h := range hashes {
		f.backup[id][h] = false
	}
	return nil
}
func (f *fakeMFA) ConsumeBackupCode(_ context.Context, id uuid.UUID, hash string, _ time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	used, ok := f.backup[id][hash]
	if !ok || used {
		return false, nil
	}
	f.backup[id][hash] = true
	return true, nil
}
func (f *fakeMFA) CountBackupCodes(_ context.Context, id uuid.UUID) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, used := range f.backup[id] {
		if !used {
			n++
		}
	}
	return n, nil
}
func (f *fakeMFA) CreateChallenge(_ context.Context, c *domain.MFAChallenge) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, o := range f.challenges {
		if o.UserID == c.UserID && o.ConsumedAt == nil {
			t := c.CreatedAt
			o.ConsumedAt = &t
		}
	}
	cc := *c
	f.challenges[c.ID] = &cc
	return nil
}
func (f *fakeMFA) FindChallengeByHash(_ context.Context, h string) (*domain.MFAChallenge, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.challenges {
		if c.TokenHash == h {
			cc := *c
			return &cc, nil
		}
	}
	return nil, domain.ErrMFAChallengeInvalid
}
func (f *fakeMFA) RegisterAttempt(_ context.Context, id uuid.UUID) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.challenges[id]
	if c == nil || c.ConsumedAt != nil {
		return 0, domain.ErrMFAChallengeInvalid
	}
	c.Attempts++
	return c.Attempts, nil
}
func (f *fakeMFA) ConsumeChallenge(_ context.Context, id uuid.UUID, now time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.challenges[id]
	if c == nil || c.ConsumedAt != nil {
		return false, nil
	}
	c.ConsumedAt = &now
	return true, nil
}

type fakePhones struct {
	rec map[uuid.UUID]*ports.PhoneRecord
}

func (f *fakePhones) Get(_ context.Context, id uuid.UUID) (*ports.PhoneRecord, error) {
	if r, ok := f.rec[id]; ok {
		c := *r
		return &c, nil
	}
	return nil, nil
}
func (f *fakePhones) SavePending(_ context.Context, id uuid.UUID, enc []byte, hint, hash string, exp time.Time) error {
	r := f.rec[id]
	if r == nil {
		r = &ports.PhoneRecord{}
		f.rec[id] = r
	}
	r.PendingEnc, r.PendingHint, r.VerifyCodeHash, r.VerifyExpiresAt, r.VerifyAttempts = enc, hint, hash, exp, 0
	return nil
}
func (f *fakePhones) RegisterAttempt(_ context.Context, id uuid.UUID) (int, error) {
	r := f.rec[id]
	if r == nil || r.PendingEnc == nil {
		return 0, domain.ErrPhoneCodeInvalid
	}
	r.VerifyAttempts++
	return r.VerifyAttempts, nil
}
func (f *fakePhones) Promote(_ context.Context, id uuid.UUID, now time.Time) (bool, error) {
	r := f.rec[id]
	if r == nil || r.PendingEnc == nil || !now.Before(r.VerifyExpiresAt) {
		return false, nil
	}
	r.PhoneEnc, r.Hint, r.Verified = r.PendingEnc, r.PendingHint, true
	r.PendingEnc, r.PendingHint, r.VerifyCodeHash = nil, "", ""
	return true, nil
}
func (f *fakePhones) Delete(_ context.Context, id uuid.UUID) error { delete(f.rec, id); return nil }

type fakeQuestions struct{ m map[uuid.UUID][2]string }

func (f *fakeQuestions) Get(_ context.Context, id uuid.UUID) (string, string, bool, error) {
	v, ok := f.m[id]
	return v[0], v[1], ok, nil
}
func (f *fakeQuestions) Upsert(_ context.Context, id uuid.UUID, code, hash string, _ time.Time) error {
	f.m[id] = [2]string{code, hash}
	return nil
}
func (f *fakeQuestions) Delete(_ context.Context, id uuid.UUID) error { delete(f.m, id); return nil }

type fakeRecovery struct {
	mu      sync.Mutex
	byID    map[uuid.UUID]*domain.RecoveryRequest
	created int
}

func (f *fakeRecovery) Create(_ context.Context, r *domain.RecoveryRequest, now time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, o := range f.byID {
		if o.UserID == r.UserID && o.ConsumedAt == nil {
			t := now
			o.ConsumedAt = &t
		}
	}
	c := *r
	f.byID[r.ID] = &c
	f.created++
	return nil
}
func (f *fakeRecovery) FindByID(_ context.Context, id uuid.UUID) (*domain.RecoveryRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r, ok := f.byID[id]; ok {
		c := *r
		return &c, nil
	}
	return nil, domain.ErrInvalidRecovery
}
func (f *fakeRecovery) FindByResetTokenHash(_ context.Context, h string) (*domain.RecoveryRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.byID {
		if r.ResetTokenHash != "" && r.ResetTokenHash == h {
			c := *r
			return &c, nil
		}
	}
	return nil, domain.ErrInvalidRecovery
}
func (f *fakeRecovery) bump(id uuid.UUID, reset bool) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.byID[id]
	if r == nil || r.ConsumedAt != nil {
		return 0, domain.ErrInvalidRecovery
	}
	if reset {
		r.ResetAttempts++
		return r.ResetAttempts, nil
	}
	r.Attempts++
	return r.Attempts, nil
}
func (f *fakeRecovery) RegisterAttempt(_ context.Context, id uuid.UUID) (int, error) {
	return f.bump(id, false)
}
func (f *fakeRecovery) RegisterResetAttempt(_ context.Context, id uuid.UUID) (int, error) {
	return f.bump(id, true)
}
func (f *fakeRecovery) MarkVerified(_ context.Context, id uuid.UUID, th string, exp, now time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.byID[id]
	if r == nil || r.VerifiedAt != nil || r.ConsumedAt != nil {
		return false, nil
	}
	r.VerifiedAt, r.ResetTokenHash, r.ResetExpiresAt = &now, th, &exp
	return true, nil
}
func (f *fakeRecovery) Consume(_ context.Context, id uuid.UUID, now time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.byID[id]
	if r == nil || r.ConsumedAt != nil {
		return false, nil
	}
	r.ConsumedAt = &now
	return true, nil
}
func (f *fakeRecovery) ConsumeAllForUser(_ context.Context, uid uuid.UUID, now time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.byID {
		if r.UserID == uid && r.ConsumedAt == nil {
			t := now
			r.ConsumedAt = &t
		}
	}
	return nil
}

type sent struct{ to, code string }
type fakeSender struct {
	msgs []sent
	err  error
}

func (f *fakeSender) SendCode(_ context.Context, to, code string, _ ports.CodePurpose) error {
	if f.err != nil {
		return f.err
	}
	f.msgs = append(f.msgs, sent{to, code})
	return nil
}

// secEnv is env plus the MFA, phone, question and recovery capabilities.
type secEnv struct {
	*env
	mfa       *fakeMFA
	phones    *fakePhones
	questions *fakeQuestions
	recovery  *fakeRecovery
	recLimit  *fakeLimiter
	email     *fakeSender
	sms       *fakeSender
	call      *fakeSender
	box       *security.SecretBox
}

func newSecEnv(t *testing.T, requiredRoles ...domain.Role) *secEnv {
	t.Helper()
	e := &env{
		users:    &fakeUsers{byID: map[uuid.UUID]*domain.User{}},
		sessions: &fakeSessions{byID: map[uuid.UUID]*domain.Session{}},
		audit:    &fakeAudit{},
		clock:    &fakeClock{now: t0},
		limiter:  newFakeLimiter(5),
	}
	box, err := security.NewSecretBox([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	s := &secEnv{
		env: e, mfa: newFakeMFA(), phones: &fakePhones{rec: map[uuid.UUID]*ports.PhoneRecord{}},
		questions: &fakeQuestions{m: map[uuid.UUID][2]string{}}, recovery: &fakeRecovery{byID: map[uuid.UUID]*domain.RecoveryRequest{}},
		recLimit: newFakeLimiter(3), email: &fakeSender{}, sms: &fakeSender{}, call: &fakeSender{}, box: box,
	}
	svc, err := NewService(Deps{
		Users: e.users, Directory: e.users, Sessions: e.sessions, Hasher: fakeHasher{}, Tokens: &fakeTokens{},
		Clock: e.clock, Audit: e.audit, Tx: fakeTx{}, Limiter: e.limiter, NewID: uuid.New, RefreshTTL: 24 * time.Hour,
		ReuseGrace: 10 * time.Second,
		MFA:        s.mfa, Box: box, Phones: s.phones, Questions: s.questions, Recovery: s.recovery,
		RecoveryLimiter: s.recLimit, MFARequiredRoles: requiredRoles,
		Senders: map[domain.RecoveryMethod]ports.CodeSender{
			domain.RecoveryEmail: s.email, domain.RecoverySMS: s.sms, domain.RecoveryCall: s.call,
		},
		Async: func(f func()) { f() },
	})
	if err != nil {
		t.Fatal(err)
	}
	e.svc = svc
	return s
}

// totpFor returns the code an authenticator holding secretB32 would show at the fake clock's time.
func totpFor(t *testing.T, secretB32 string, at time.Time) string {
	t.Helper()
	secret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secretB32)
	if err != nil {
		t.Fatal(err)
	}
	return domain.TOTPCode(secret, domain.TOTPStep(at))
}
