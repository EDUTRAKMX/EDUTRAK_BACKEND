package app_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// Phase 8 contracts, end to end (HTTP -> use case -> PostgreSQL) and validated against api/openapi.yaml:
//   - GET /api/users                 academic directory for the DIRECTOR (D-05)
//   - GET /api/academic/terms/relevant  terms of the caller's academic context (D-12)

const (
	usersPath    = "/api/users"
	relevantPath = "/api/academic/terms/relevant"
)

func dataOf(t *testing.T, m map[string]any) []map[string]any {
	t.Helper()
	raw, ok := m["data"].([]any)
	if !ok {
		t.Fatalf("no data array in %v", m)
	}
	out := make([]map[string]any, len(raw))
	for i, r := range raw {
		out[i], _ = r.(map[string]any)
	}
	return out
}

func numbersOf(es []map[string]any) []string {
	out := make([]string, len(es))
	for i, e := range es {
		out[i], _ = e["institutional_number"].(string)
	}
	return out
}

func TestDirectoryEndpoint(t *testing.T) {
	_, router := loadSpec(t)
	w := newWorld(t)
	c := &contract{t: t, w: w, router: router}

	// Extra people created through the real ADMIN endpoint: two roles at once, plus an ADMIN who also tutors.
	w.must("admin", "POST", "/api/admin/users", `{"institutional_number":"30000010","first_name":"Docente","last_name":"Doble","password":"temporary-passphrase-123","roles":["TEACHER","TUTOR"]}`, 201)
	w.must("admin", "POST", "/api/admin/users", `{"institutional_number":"50000010","first_name":"Admin","last_name":"Tutor","password":"temporary-passphrase-123","roles":["ADMIN","TUTOR"]}`, 201)
	w.must("admin", "POST", "/api/admin/users", `{"institutional_number":"40000010","first_name":"Alumno","last_name":"Baja","password":"temporary-passphrase-123","roles":["STUDENT"]}`, 201)
	if _, err := w.db.Q(context.Background()).Exec(context.Background(), `UPDATE users SET is_active = false WHERE institutional_number = '40000010'`); err != nil {
		t.Fatal(err)
	}

	t.Run("authentication is required", func(t *testing.T) {
		for _, tok := range []string{"", "garbage.token.value"} {
			if r := w.c.do("GET", usersPath, tok, ""); r.status != 401 {
				t.Errorf("token %q: %d, want 401", tok, r.status)
			}
		}
	})

	t.Run("only the DIRECTOR; every other role is refused, even for a harmless filter", func(t *testing.T) {
		for _, who := range []string{"admin", "teacher", "teacher2", "tutor", "tutor2", "s1", "s2"} {
			for _, q := range []string{"", "?role=STUDENT", "?q=Nombre"} {
				w.expect(who, "GET", usersPath+q, "", 403, "forbidden")
			}
		}
	})

	t.Run("the director gets the academic people, each once, without admins or directors", func(t *testing.T) {
		m := c.call("director", "GET", usersPath+"?limit=200", "", 200)
		es := dataOf(t, m)
		// 2 teachers + 2 tutors + 4 students (world) + Doble + Admin Tutor = 10 active; Baja is inactive; admin and director excluded.
		if len(es) != 10 || m["total"].(float64) != 10 {
			t.Fatalf("got %d entries, total %v: %v", len(es), m["total"], numbersOf(es))
		}
		seen := map[string]bool{}
		for _, e := range es {
			n := e["institutional_number"].(string)
			if seen[n] {
				t.Errorf("%s listed twice", n)
			}
			seen[n] = true
			if n == "10000001" || n == "20000001" {
				t.Errorf("non-academic account %s listed", n)
			}
			for _, r := range e["roles"].([]any) {
				if r != "TEACHER" && r != "TUTOR" && r != "STUDENT" {
					t.Errorf("%s exposes role %v", n, r)
				}
			}
		}
		for _, e := range es {
			if e["institutional_number"] == "50000010" {
				if roles := e["roles"].([]any); len(roles) != 1 || roles[0] != "TUTOR" {
					t.Errorf("ADMIN membership leaked: %v", roles)
				}
			}
			if e["institutional_number"] == "30000010" {
				if roles := e["roles"].([]any); len(roles) != 2 {
					t.Errorf("both academic roles expected: %v", roles)
				}
			}
		}
	})

	t.Run("response has exactly the documented fields and no secrets", func(t *testing.T) {
		r := w.do("director", "GET", usersPath+"?limit=200", "")
		for _, banned := range []string{"password", "hash", "argon", "token", "email", "uttcampus", "must_change", "session", "refresh"} {
			if strings.Contains(strings.ToLower(r.body), banned) {
				t.Errorf("response contains %q", banned)
			}
		}
		for _, e := range dataOf(t, r.json(t)) {
			if len(e) != 6 {
				t.Fatalf("entry has %d fields: %v", len(e), e)
			}
		}
	})

	t.Run("filters: role, status, search and paging", func(t *testing.T) {
		tutors := dataOf(t, c.call("director", "GET", usersPath+"?role=TUTOR&limit=200", "", 200))
		if got := numbersOf(tutors); len(got) != 4 { // tutor, tutor2, Doble, Admin Tutor
			t.Fatalf("tutors = %v", got)
		}
		students := dataOf(t, c.call("director", "GET", usersPath+"?role=STUDENT", "", 200))
		if len(students) != 4 {
			t.Fatalf("active students = %v", numbersOf(students))
		}
		all := dataOf(t, c.call("director", "GET", usersPath+"?role=STUDENT&status=all", "", 200))
		inactive := dataOf(t, c.call("director", "GET", usersPath+"?status=inactive", "", 200))
		if len(all) != 5 || len(inactive) != 1 || inactive[0]["is_active"] != false || inactive[0]["institutional_number"] != "40000010" {
			t.Fatalf("all=%d inactive=%v", len(all), inactive)
		}
		byName := dataOf(t, c.call("director", "GET", usersPath+"?q=DOBLE", "", 200))
		byNumber := dataOf(t, c.call("director", "GET", usersPath+"?q=40000003", "", 200))
		if len(byName) != 1 || len(byNumber) != 1 || byNumber[0]["institutional_number"] != "40000003" {
			t.Fatalf("name=%v number=%v", numbersOf(byName), numbersOf(byNumber))
		}
		p1 := c.call("director", "GET", usersPath+"?limit=4&offset=0", "", 200)
		p3 := c.call("director", "GET", usersPath+"?limit=4&offset=8", "", 200)
		if len(dataOf(t, p1)) != 4 || len(dataOf(t, p3)) != 2 || p1["total"] != p3["total"] || p3["offset"].(float64) != 8 || p1["limit"].(float64) != 4 {
			t.Fatalf("p1=%v p3=%v", p1, p3)
		}
		empty := c.call("director", "GET", usersPath+"?q=nadie-con-este-nombre", "", 200)
		if len(dataOf(t, empty)) != 0 || empty["total"].(float64) != 0 {
			t.Fatalf("empty = %v", empty)
		}
		beyond := c.call("director", "GET", usersPath+"?offset=500", "", 200)
		if len(dataOf(t, beyond)) != 0 || beyond["total"].(float64) != 10 {
			t.Fatalf("beyond = %v", beyond)
		}
	})

	t.Run("invalid parameters are 422 with a stable code", func(t *testing.T) {
		for q, code := range map[string]string{
			"?limit=0": "invalid_paging", "?limit=201": "invalid_paging", "?limit=x": "invalid_paging", "?offset=-1": "invalid_paging",
			"?role=ADMIN": "invalid_filter", "?role=DIRECTOR": "invalid_filter", "?role=teacher": "invalid_filter",
			"?status=banned": "invalid_filter", "?q=" + strings.Repeat("a", 101): "invalid_filter",
		} {
			w.expect("director", "GET", usersPath+q, "", 422, code)
		}
	})

	t.Run("a new account that must still change its password cannot browse people", func(t *testing.T) {
		// Created by an ADMIN, so it has must_change_password; log in as it and try.
		w.must("admin", "POST", "/api/admin/users", `{"institutional_number":"20000009","first_name":"Director","last_name":"Nuevo","password":"temporary-passphrase-123","roles":["DIRECTOR"]}`, 201)
		login := w.c.do("POST", "/api/auth/login", "", `{"institutional_number":"20000009","password":"temporary-passphrase-123"}`).json(t)
		tok := login["access_token"].(string)
		if r := w.c.do("GET", usersPath, tok, ""); r.status != 403 || r.errCode(t) != "password_change_required" {
			t.Fatalf("got %d %s", r.status, r.body)
		}
	})

	t.Run("existing identity endpoints are unchanged", func(t *testing.T) {
		w.expect("teacher", "POST", "/api/admin/users", `{}`, 403, "forbidden")
		w.expect("director", "POST", "/api/admin/users", `{}`, 403, "forbidden")
		w.must("s1", "GET", "/api/auth/me", "", 200)
	})
}

func TestRelevantTermsEndpoint(t *testing.T) {
	_, router := loadSpec(t)
	w := newWorld(t)
	c := &contract{t: t, w: w, router: router}
	career, subject, term := w.seedPlan() // term "2026-1" is ACTIVE

	group := idOf(w.must("director", "POST", "/api/academic/groups",
		fmt.Sprintf(`{"academic_term_id":%q,"career_id":%q,"code":"2A","level":2,"tutor_id":%q}`, term, career, w.ids["tutor"]), 201))
	w.must("director", "POST", "/api/academic/groups/"+group+"/enrollments", fmt.Sprintf(`{"student_id":%q}`, w.ids["s1"]), 201)
	w.must("director", "POST", "/api/academic/groups/"+group+"/teaching-assignments", fmt.Sprintf(`{"subject_id":%q,"teacher_id":%q}`, subject, w.ids["teacher"]), 201)
	// Two more terms the fixture people have nothing to do with: one draft, one closed.
	draft := idOf(w.must("director", "POST", "/api/academic/terms", `{"name":"2026-2","start_date":"2026-05-04","end_date":"2026-08-28"}`, 201))
	closed := idOf(w.must("director", "POST", "/api/academic/terms", `{"name":"2025-2","start_date":"2025-08-04","end_date":"2025-12-12"}`, 201))
	w.must("director", "POST", "/api/academic/terms/"+closed+"/activate", "", 200)
	w.must("director", "POST", "/api/academic/terms/"+closed+"/close", "", 200)

	ids := func(who, query string) []string {
		t.Helper()
		var out []string
		for _, e := range dataOf(t, c.call(who, "GET", relevantPath+query, "", 200)) {
			out = append(out, idOf(e))
		}
		return out
	}
	only := func(got []string, want ...string) bool {
		if len(got) != len(want) {
			return false
		}
		for i := range want {
			if got[i] != want[i] {
				return false
			}
		}
		return true
	}

	t.Run("authentication is required", func(t *testing.T) {
		for _, tok := range []string{"", "garbage.token.value"} {
			if r := w.c.do("GET", relevantPath, tok, ""); r.status != 401 {
				t.Errorf("token %q: %d, want 401", tok, r.status)
			}
		}
	})
	t.Run("the director sees every term in every state", func(t *testing.T) {
		got := ids("director", "")
		if len(got) != 3 || got[0] != draft || got[1] != term || got[2] != closed { // start_date descending
			t.Fatalf("director = %v (draft %s, active %s, closed %s)", got, draft, term, closed)
		}
	})
	t.Run("teacher, tutor and student see only the term of their group", func(t *testing.T) {
		for _, who := range []string{"teacher", "tutor", "s1"} {
			if got := ids(who, ""); !only(got, term) {
				t.Errorf("%s = %v, want [%s]", who, got, term)
			}
		}
	})
	t.Run("unrelated people get an empty list, not an error and not a guess", func(t *testing.T) {
		for _, who := range []string{"teacher2", "tutor2", "s2", "s3"} {
			m := c.call(who, "GET", relevantPath, "", 200)
			if d, ok := m["data"].([]any); !ok || len(d) != 0 {
				t.Errorf("%s = %v, want {\"data\":[]}", who, m)
			}
		}
	})
	t.Run("an account that is only ADMIN is refused", func(t *testing.T) {
		w.expect("admin", "GET", relevantPath, "", 403, "forbidden")
	})
	t.Run("status filter and validation", func(t *testing.T) {
		if got := ids("director", "?status=active"); !only(got, term) {
			t.Errorf("active = %v", got)
		}
		if got := ids("director", "?status=closed"); !only(got, closed) {
			t.Errorf("closed = %v", got)
		}
		if got := ids("teacher", "?status=closed"); len(got) != 0 {
			t.Errorf("teacher closed = %v", got)
		}
		w.expect("teacher", "GET", relevantPath+"?status=archived", "", 422, "invalid_filter")
		w.expect("director", "GET", relevantPath+"?status=ACTIVE", "", 422, "invalid_filter")
	})
	t.Run("several ACTIVE terms are allowed and none is chosen for the client", func(t *testing.T) {
		w.must("director", "POST", "/api/academic/terms/"+draft+"/activate", "", 200)
		got := ids("director", "?status=active")
		if len(got) != 2 {
			t.Fatalf("both active terms must be returned, got %v", got)
		}
		// a teacher of a group in each term sees both
		g2 := idOf(w.must("director", "POST", "/api/academic/groups",
			fmt.Sprintf(`{"academic_term_id":%q,"career_id":%q,"code":"2B","level":2}`, draft, career), 201))
		w.must("director", "POST", "/api/academic/groups/"+g2+"/teaching-assignments", fmt.Sprintf(`{"subject_id":%q,"teacher_id":%q}`, subject, w.ids["teacher"]), 201)
		if got := ids("teacher", "?status=active"); len(got) != 2 {
			t.Fatalf("teacher in two active terms = %v", got)
		}
		if got := ids("tutor", "?status=active"); !only(got, term) {
			t.Fatalf("the tutor of one group only sees its term: %v", got)
		}
	})
	t.Run("a withdrawn student or a replaced tutor loses the context at once", func(t *testing.T) {
		w.must("director", "PUT", "/api/academic/groups/"+group+"/tutor", fmt.Sprintf(`{"tutor_id":%q}`, w.ids["tutor2"]), 200)
		if got := ids("tutor", ""); len(got) != 0 {
			t.Errorf("former tutor still sees %v", got)
		}
		if got := ids("tutor2", ""); !only(got, term) {
			t.Errorf("new tutor = %v", got)
		}
		if _, err := w.db.Q(context.Background()).Exec(context.Background(), `UPDATE enrollments SET status = 'WITHDRAWN' WHERE student_id = $1`, w.ids["s1"]); err != nil {
			t.Fatal(err)
		}
		if got := ids("s1", ""); len(got) != 0 {
			t.Errorf("withdrawn student still sees %v", got)
		}
	})
	t.Run("reading the relevant terms opens no administrative operation", func(t *testing.T) {
		draftBody := `{"name":"2027-1","start_date":"2027-01-04","end_date":"2027-04-30"}`
		for _, who := range []string{"teacher", "tutor2", "s2", "admin"} {
			w.expect(who, "GET", "/api/academic/terms", "", 403, "forbidden")
			w.expect(who, "GET", "/api/academic/terms/"+term, "", 403, "forbidden")
			w.expect(who, "POST", "/api/academic/terms", draftBody, 403, "forbidden")
			w.expect(who, "POST", "/api/academic/terms/"+term+"/activate", "", 403, "forbidden")
			w.expect(who, "POST", "/api/academic/terms/"+term+"/close", "", 403, "forbidden")
		}
		for _, m := range []string{"POST", "PUT", "PATCH", "DELETE"} {
			if r := w.do("director", m, relevantPath, `{}`); r.status != 405 {
				t.Errorf("%s %s = %d, want 405", m, relevantPath, r.status)
			}
		}
		// the literal route does not shadow ids: an unknown id is still 404 for the director
		w.expect("director", "GET", "/api/academic/terms/"+uuid.NewString(), "", 404, "term_not_found")
		w.expect("director", "GET", "/api/academic/terms/not-a-uuid", "", 404, "term_not_found")
	})
}
