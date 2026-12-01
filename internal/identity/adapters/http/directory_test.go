package http

import (
	"encoding/json"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/edutrak/backend/internal/identity/domain"
	"github.com/google/uuid"
)

func directoryServer() (http.Handler, *stubService) {
	svc := &stubService{principals: map[string]domain.Principal{}}
	for _, r := range []domain.Role{domain.RoleStudent, domain.RoleTeacher, domain.RoleTutor, domain.RoleDirector, domain.RoleAdmin} {
		svc.principals[string(r)] = domain.Principal{UserID: uuid.New(), Roles: []domain.Role{r}}
	}
	svc.principals["pending-director"] = domain.Principal{UserID: uuid.New(), Roles: []domain.Role{domain.RoleDirector}, MustChangePassword: true}
	svc.directory = []domain.DirectoryEntry{{
		ID: uuid.New(), InstitutionalNumber: "30000001", FirstName: "Docente", LastName: "Ficticio",
		Roles: []domain.Role{domain.RoleTeacher}, IsActive: true,
	}}
	return newServer(svc), svc
}

func TestDirectoryRequiresAuthentication(t *testing.T) {
	h, svc := directoryServer()
	for name, tok := range map[string]string{"no token": "", "invalid token": "bogus"} {
		if rec := do(h, "GET", "/api/users", tok, ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: status %d, want 401", name, rec.Code)
		}
	}
	if len(svc.called) != 0 {
		t.Fatalf("use case invoked without authentication: %v", svc.called)
	}
}

func TestDirectoryIsDirectorOnly(t *testing.T) {
	h, _ := directoryServer()
	for _, who := range []string{"STUDENT", "TEACHER", "TUTOR", "ADMIN"} {
		rec := do(h, "GET", "/api/users", who, "")
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s: status %d, want 403", who, rec.Code)
		}
	}
	if rec := do(h, "GET", "/api/users", "DIRECTOR", ""); rec.Code != http.StatusOK {
		t.Fatalf("DIRECTOR: status %d, want 200: %s", rec.Code, rec.Body.String())
	}
	// An account that still has to change its password cannot browse people.
	if rec := do(h, "GET", "/api/users", "pending-director", ""); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "password_change_required") {
		t.Fatalf("pending password change: %d %s", rec.Code, rec.Body.String())
	}
}

func TestDirectoryResponseShapeHasNoSensitiveFields(t *testing.T) {
	h, _ := directoryServer()
	rec := do(h, "GET", "/api/users", "DIRECTOR", "")
	var body struct {
		Data   []map[string]any `json:"data"`
		Total  int              `json:"total"`
		Limit  int              `json:"limit"`
		Offset int              `json:"offset"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Data) != 1 || body.Total != 1 || body.Limit != 50 || body.Offset != 0 {
		t.Fatalf("unexpected envelope: %+v", body)
	}
	var keys []string
	for k := range body.Data[0] {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	want := []string{"first_name", "id", "institutional_number", "is_active", "last_name", "roles"}
	if !reflect.DeepEqual(keys, want) {
		t.Fatalf("response fields = %v, want exactly %v", keys, want)
	}
	for _, banned := range []string{"password", "hash", "token", "email", "session", "must_change"} {
		if strings.Contains(strings.ToLower(rec.Body.String()), banned) {
			t.Errorf("response mentions %q: %s", banned, rec.Body.String())
		}
	}
}

func TestDirectoryQueryParsing(t *testing.T) {
	h, svc := directoryServer()
	rec := do(h, "GET", "/api/users?role=TUTOR&q=ana&status=all&limit=20&offset=40", "DIRECTOR", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	f := svc.lastFilter
	if f.Role == nil || *f.Role != domain.RoleTutor || f.Query != "ana" || f.Status != domain.DirectoryAll || f.Limit != 20 || f.Offset != 40 {
		t.Fatalf("filter not parsed as sent: %+v", f)
	}

	for name, tc := range map[string]struct{ path, code string }{
		"limit not a number":      {"/api/users?limit=abc", "invalid_paging"},
		"limit zero is explicit":  {"/api/users?limit=0", "invalid_paging"},
		"offset not a number":     {"/api/users?offset=-x", "invalid_paging"},
		"offset negative":         {"/api/users?offset=-1", "invalid_paging"},
		"limit too large":         {"/api/users?limit=201", "invalid_paging"},
		"unknown role":            {"/api/users?role=HACKER", "invalid_filter"},
		"admin role not listable": {"/api/users?role=ADMIN", "invalid_filter"},
		"unknown status":          {"/api/users?status=banned", "invalid_filter"},
		"query too long":          {"/api/users?q=" + strings.Repeat("a", 101), "invalid_filter"},
	} {
		rec := do(h, "GET", tc.path, "DIRECTOR", "")
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"`+tc.code+`"`) {
			t.Errorf("%s: %d %s, want 422 %s", name, rec.Code, rec.Body.String(), tc.code)
		}
	}
}

func TestDirectoryRejectsNonGet(t *testing.T) {
	h, _ := directoryServer()
	for _, m := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		if rec := do(h, m, "/api/users", "DIRECTOR", `{}`); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s /api/users = %d, want 405", m, rec.Code)
		}
	}
}
