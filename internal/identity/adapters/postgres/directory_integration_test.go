package postgres_test

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	idpg "github.com/edutrak/backend/internal/identity/adapters/postgres"
	"github.com/edutrak/backend/internal/identity/domain"
	"github.com/edutrak/backend/internal/platform/database"
	"github.com/edutrak/backend/internal/platform/database/dbtest"
	"github.com/google/uuid"
)

// seedPerson inserts a fictitious user straight through the repository.
func seedPerson(t *testing.T, db *database.DB, number, first, last string, active bool, roles ...domain.Role) uuid.UUID {
	t.Helper()
	u := &domain.User{
		ID: uuid.New(), InstitutionalNumber: number, Email: domain.NewInstitutionalEmail(number), PasswordHash: "not-a-real-hash",
		FirstName: first, LastName: last, IsActive: active, Roles: roles,
	}
	if err := idpg.NewUserRepository(db).Create(context.Background(), u); err != nil {
		t.Fatalf("create %s: %v", number, err)
	}
	return u.ID
}

func numbers(es []domain.DirectoryEntry) []string {
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = e.InstitutionalNumber
	}
	return out
}

// The directory query runs against a real PostgreSQL: roles, status, search, paging and order are SQL.
func TestDirectoryOnPostgres(t *testing.T) {
	db := dbtest.New(t)
	ctx := context.Background()
	repo := idpg.NewUserRepository(db)

	seedPerson(t, db, "10000001", "Admin", "Solo", true, domain.RoleAdmin)
	seedPerson(t, db, "20000001", "Directora", "Prueba", true, domain.RoleDirector)
	seedPerson(t, db, "30000001", "Ana", "Zamora", true, domain.RoleTeacher)
	seedPerson(t, db, "30000002", "Beto", "Aguilar", true, domain.RoleTeacher, domain.RoleTutor) // two academic roles
	seedPerson(t, db, "30000003", "Carla", "Aguilar", false, domain.RoleTeacher)                 // inactive
	seedPerson(t, db, "50000001", "Dora", "Méndez", true, domain.RoleTutor, domain.RoleAdmin)    // academic + admin
	seedPerson(t, db, "40000001", "Elisa", "100%_Sánchez", true, domain.RoleStudent)             // LIKE wildcards in the name
	seedPerson(t, db, "40000002", "Fabián", "Núñez", true, domain.RoleStudent)
	seedPerson(t, db, "40000003", "Fabián", "Núñez", true, domain.RoleStudent) // same name, different number
	role := func(r domain.Role) *domain.Role { return &r }
	list := func(f domain.DirectoryFilter) ([]domain.DirectoryEntry, int) {
		t.Helper()
		f, err := f.Normalize()
		if err != nil {
			t.Fatal(err)
		}
		es, total, err := repo.ListDirectory(ctx, f)
		if err != nil {
			t.Fatalf("ListDirectory(%+v): %v", f, err)
		}
		return es, total
	}

	t.Run("only people with an academic role, active by default, each once, ordered by last name", func(t *testing.T) {
		es, total := list(domain.DirectoryFilter{})
		// "100%_Sánchez" (digits sort first), Aguilar Beto, Méndez Dora, Núñez x2 (tie broken by number), Zamora Ana.
		// Carla Aguilar is inactive; the admin and the director hold no academic role.
		want := []string{"40000001", "30000002", "50000001", "40000002", "40000003", "30000001"}
		if !reflect.DeepEqual(numbers(es), want) || total != len(want) {
			t.Fatalf("got %v (total %d), want %v", numbers(es), total, want)
		}
	})
	t.Run("ADMIN and DIRECTOR roles are never returned", func(t *testing.T) {
		es, _ := list(domain.DirectoryFilter{Status: domain.DirectoryAll})
		for _, e := range es {
			for _, r := range e.Roles {
				if !domain.IsDirectoryRole(r) {
					t.Errorf("%s exposes role %s", e.InstitutionalNumber, r)
				}
			}
			if e.InstitutionalNumber == "10000001" || e.InstitutionalNumber == "20000001" {
				t.Errorf("non-academic account %s listed", e.InstitutionalNumber)
			}
		}
	})
	t.Run("a person holding two academic roles appears once, with both roles", func(t *testing.T) {
		es, total := list(domain.DirectoryFilter{Query: "30000002"})
		if len(es) != 1 || total != 1 || !reflect.DeepEqual(es[0].Roles, []domain.Role{domain.RoleTeacher, domain.RoleTutor}) {
			t.Fatalf("got %+v (total %d)", es, total)
		}
	})
	t.Run("role filter keeps people holding that role even if they have others", func(t *testing.T) {
		tutors, _ := list(domain.DirectoryFilter{Role: role(domain.RoleTutor)})
		if !reflect.DeepEqual(numbers(tutors), []string{"30000002", "50000001"}) {
			t.Fatalf("tutors = %v", numbers(tutors))
		}
		teachers, _ := list(domain.DirectoryFilter{Role: role(domain.RoleTeacher), Status: domain.DirectoryAll})
		if !reflect.DeepEqual(numbers(teachers), []string{"30000002", "30000003", "30000001"}) {
			t.Fatalf("teachers = %v", numbers(teachers))
		}
		students, total := list(domain.DirectoryFilter{Role: role(domain.RoleStudent)})
		if len(students) != 3 || total != 3 {
			t.Fatalf("students = %v", numbers(students))
		}
	})
	t.Run("status filter", func(t *testing.T) {
		inactive, _ := list(domain.DirectoryFilter{Status: domain.DirectoryInactive})
		if !reflect.DeepEqual(numbers(inactive), []string{"30000003"}) || inactive[0].IsActive {
			t.Fatalf("inactive = %+v", inactive)
		}
		all, total := list(domain.DirectoryFilter{Status: domain.DirectoryAll})
		if len(all) != 7 || total != 7 {
			t.Fatalf("all = %v", numbers(all))
		}
	})
	t.Run("search is case-insensitive over first+last, last+first and the number", func(t *testing.T) {
		for q, want := range map[string][]string{
			"ana zamora":   {"30000001"},
			"ZAMORA ana":   {"30000001"},
			"zamora":       {"30000001"},
			"4000000":      {"40000001", "40000002", "40000003"},
			"fabián núñez": {"40000002", "40000003"},
			"méndez":       {"50000001"},
			"nadie-asi":    {},
			"  aguilar  ":  {"30000002"}, // trimmed; Carla (inactive) hidden by default
		} {
			es, total := list(domain.DirectoryFilter{Query: q})
			if len(es) != len(want) || total != len(want) || (len(want) > 0 && !reflect.DeepEqual(numbers(es), want)) {
				t.Errorf("q=%q: got %v (total %d), want %v", q, numbers(es), total, want)
			}
		}
	})
	t.Run("LIKE wildcards in the search are literal", func(t *testing.T) {
		if es, _ := list(domain.DirectoryFilter{Query: "%"}); len(es) != 1 || es[0].InstitutionalNumber != "40000001" {
			t.Fatalf(`q="%%": %v`, numbers(es))
		}
		if es, _ := list(domain.DirectoryFilter{Query: "_"}); len(es) != 1 || es[0].InstitutionalNumber != "40000001" {
			t.Fatalf(`q="_": %v`, numbers(es))
		}
		if es, _ := list(domain.DirectoryFilter{Query: `\`}); len(es) != 0 {
			t.Fatalf(`q="\\": %v`, numbers(es))
		}
	})
	t.Run("SQL injection attempts are plain text", func(t *testing.T) {
		for _, q := range []string{`'; DROP TABLE users; --`, `" OR 1=1 --`, `x' OR '1'='1`, `%' OR '%'='%`} {
			es, total := list(domain.DirectoryFilter{Query: q})
			if len(es) != 0 || total != 0 {
				t.Errorf("q=%q matched %v", q, numbers(es))
			}
		}
		if _, total := list(domain.DirectoryFilter{Status: domain.DirectoryAll}); total != 7 {
			t.Fatalf("users table changed: total=%d", total)
		}
	})
	t.Run("paging is stable, complete and reports the total", func(t *testing.T) {
		full, total := list(domain.DirectoryFilter{Status: domain.DirectoryAll})
		var paged []string
		for off := 0; off < total; off += 3 {
			page, tot := list(domain.DirectoryFilter{Status: domain.DirectoryAll, Limit: 3, Offset: off})
			if tot != total {
				t.Fatalf("total changed across pages: %d vs %d", tot, total)
			}
			paged = append(paged, numbers(page)...)
		}
		if !reflect.DeepEqual(paged, numbers(full)) {
			t.Fatalf("pages %v != full %v", paged, numbers(full))
		}
		beyond, tot := list(domain.DirectoryFilter{Status: domain.DirectoryAll, Limit: 3, Offset: 100})
		if len(beyond) != 0 || tot != total {
			t.Fatalf("beyond the end: %v total %d", beyond, tot)
		}
	})
	t.Run("same name and different number: the order is deterministic", func(t *testing.T) {
		for i := 0; i < 5; i++ {
			es, _ := list(domain.DirectoryFilter{Query: "núñez"})
			if !reflect.DeepEqual(numbers(es), []string{"40000002", "40000003"}) {
				t.Fatalf("run %d: %v", i, numbers(es))
			}
		}
	})
	t.Run("an empty directory is an empty list, not an error", func(t *testing.T) {
		empty := dbtest.New(t)
		es, total, err := idpg.NewUserRepository(empty).ListDirectory(ctx, domain.DirectoryFilter{Status: domain.DirectoryActive, Limit: 50})
		if err != nil || es == nil || len(es) != 0 || total != 0 {
			t.Fatalf("got %#v %d %v", es, total, err)
		}
	})
	t.Run("the response carries nothing but the directory fields", func(t *testing.T) {
		es, _ := list(domain.DirectoryFilter{Query: "30000001"})
		rendered := fmt.Sprintf("%+v", es)
		for _, banned := range []string{"not-a-real-hash", "uttcampus", "@"} {
			if strings.Contains(rendered, banned) {
				t.Errorf("entry leaks %q: %s", banned, rendered)
			}
		}
	})
}
