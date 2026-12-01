package application

import (
	"context"
	"errors"
	"testing"

	"github.com/edutrak/backend/internal/identity/domain"
)

func directoryEnv(t *testing.T) (*env, map[string]domain.Principal) {
	t.Helper()
	e := newEnv(t)
	people := map[string]domain.Principal{}
	for name, spec := range map[string]struct {
		number string
		roles  []domain.Role
	}{
		"admin":    {"10000001", []domain.Role{domain.RoleAdmin}},
		"director": {"20000001", []domain.Role{domain.RoleDirector}},
		"teacher":  {"30000001", []domain.Role{domain.RoleTeacher}},
		"tutor":    {"50000001", []domain.Role{domain.RoleTutor}},
		"student":  {"40000001", []domain.Role{domain.RoleStudent}},
	} {
		people[name] = principalOf(e.addUser(spec.number, true, spec.roles...))
	}
	return e, people
}

func TestListDirectoryAuthorization(t *testing.T) {
	e, who := directoryEnv(t)
	ctx := context.Background()

	t.Run("the director may list", func(t *testing.T) {
		entries, total, err := e.svc.ListDirectory(ctx, who["director"], domain.DirectoryFilter{})
		if err != nil {
			t.Fatal(err)
		}
		if total != 3 || len(entries) != 3 { // teacher, tutor and student; never the admin or the director
			t.Fatalf("got %d entries (total %d), want 3", len(entries), total)
		}
	})
	for _, name := range []string{"admin", "teacher", "tutor", "student"} {
		t.Run(name+" is forbidden", func(t *testing.T) {
			_, _, err := e.svc.ListDirectory(ctx, who[name], domain.DirectoryFilter{})
			if !errors.Is(err, domain.ErrForbidden) {
				t.Fatalf("got %v, want ErrForbidden", err)
			}
		})
	}
	t.Run("a principal without roles is forbidden", func(t *testing.T) {
		if _, _, err := e.svc.ListDirectory(ctx, domain.Principal{}, domain.DirectoryFilter{}); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("a user who is DIRECTOR and also ADMIN may list (the director role is what counts)", func(t *testing.T) {
		both := principalOf(e.addUser("20000002", true, domain.RoleDirector, domain.RoleAdmin))
		if _, _, err := e.svc.ListDirectory(ctx, both, domain.DirectoryFilter{}); err != nil {
			t.Fatal(err)
		}
	})
}

func TestListDirectoryValidatesBeforeQuerying(t *testing.T) {
	e, who := directoryEnv(t)
	admin := domain.RoleAdmin
	_, _, err := e.svc.ListDirectory(context.Background(), who["director"], domain.DirectoryFilter{Role: &admin})
	if !errors.Is(err, domain.ErrInvalidDirectoryFilter) {
		t.Fatalf("got %v, want ErrInvalidDirectoryFilter", err)
	}
	if _, _, err = e.svc.ListDirectory(context.Background(), who["director"], domain.DirectoryFilter{Limit: 500}); !errors.Is(err, domain.ErrInvalidPaging) {
		t.Fatalf("got %v, want ErrInvalidPaging", err)
	}
	// An unauthorized caller learns nothing about the validity of the filter.
	if _, _, err = e.svc.ListDirectory(context.Background(), who["student"], domain.DirectoryFilter{Limit: 500}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("got %v, want ErrForbidden", err)
	}
}

func TestListDirectoryFilteringPagingAndOrder(t *testing.T) {
	e, who := directoryEnv(t)
	ctx := context.Background()
	mk := func(number, first, last string, active bool, roles ...domain.Role) {
		u := e.addUser(number, active, roles...)
		u.FirstName, u.LastName = first, last
	}
	mk("30000010", "Ana", "Zamora", true, domain.RoleTeacher, domain.RoleTutor) // two academic roles, one entry
	mk("30000011", "Beto", "Aguilar", false, domain.RoleTeacher)                // inactive
	mk("30000012", "Carla", "Zamora", true, domain.RoleTutor, domain.RoleAdmin)
	teacher := domain.RoleTeacher

	t.Run("a person with several roles appears once and the admin role is never returned", func(t *testing.T) {
		entries, _, err := e.svc.ListDirectory(ctx, who["director"], domain.DirectoryFilter{Query: "zamora"})
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 2 {
			t.Fatalf("got %d entries, want 2", len(entries))
		}
		for _, en := range entries {
			for _, r := range en.Roles {
				if !domain.IsDirectoryRole(r) {
					t.Errorf("%s leaked role %s", en.InstitutionalNumber, r)
				}
			}
		}
	})
	t.Run("inactive accounts are hidden by default and shown on request", func(t *testing.T) {
		def, _, _ := e.svc.ListDirectory(ctx, who["director"], domain.DirectoryFilter{Role: &teacher})
		for _, en := range def {
			if !en.IsActive {
				t.Errorf("inactive %s listed by default", en.InstitutionalNumber)
			}
		}
		all, _, _ := e.svc.ListDirectory(ctx, who["director"], domain.DirectoryFilter{Role: &teacher, Status: domain.DirectoryAll})
		inactive, _, _ := e.svc.ListDirectory(ctx, who["director"], domain.DirectoryFilter{Role: &teacher, Status: domain.DirectoryInactive})
		if len(all) != len(def)+1 || len(inactive) != 1 || inactive[0].InstitutionalNumber != "30000011" {
			t.Fatalf("all=%d default=%d inactive=%v", len(all), len(def), inactive)
		}
	})
	t.Run("paging reports the total and an offset beyond the end is an empty page", func(t *testing.T) {
		page, total, err := e.svc.ListDirectory(ctx, who["director"], domain.DirectoryFilter{Limit: 2, Offset: 0})
		if err != nil || len(page) != 2 || total < 5 {
			t.Fatalf("page=%d total=%d err=%v", len(page), total, err)
		}
		empty, total2, err := e.svc.ListDirectory(ctx, who["director"], domain.DirectoryFilter{Limit: 2, Offset: 1000})
		if err != nil || len(empty) != 0 || total2 != total {
			t.Fatalf("empty=%d total=%d (want %d) err=%v", len(empty), total2, total, err)
		}
	})
	t.Run("no match is an empty list, never an error", func(t *testing.T) {
		entries, total, err := e.svc.ListDirectory(ctx, who["director"], domain.DirectoryFilter{Query: "no-such-person"})
		if err != nil || len(entries) != 0 || total != 0 {
			t.Fatalf("%v %d %v", entries, total, err)
		}
	})
}
