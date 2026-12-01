package application

import (
	"testing"
	"time"

	"github.com/edutrak/backend/internal/academic/domain"
	iddomain "github.com/edutrak/backend/internal/identity/domain"
	"github.com/google/uuid"
)

func termIDs(ts []domain.Term) map[uuid.UUID]bool {
	out := map[uuid.UUID]bool{}
	for _, t := range ts {
		out[t.ID] = true
	}
	return out
}

// otherTerm adds a second term (any status) that no group of the standard fixture belongs to.
func (e *env) otherTerm(name string, status domain.TermStatus) *domain.Term {
	t := &domain.Term{ID: uuid.New(), Name: name, Status: status,
		StartDate: time.Date(2025, 8, 4, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2025, 12, 12, 0, 0, 0, 0, time.UTC)}
	e.st.terms[t.ID] = t
	return t
}

func TestListRelevantTermsScopesByRelation(t *testing.T) {
	e := newEnv(t)
	g, _ := e.groupWithAssignment() // group in e.term, tutor e.tutor, teacher e.teacher
	if _, err := e.svc.EnrollStudent(ctx, e.director, g.ID, e.student.UserID); err != nil {
		t.Fatal(err)
	}
	closed := e.otherTerm("2025-2", domain.TermClosed)
	draft := e.otherTerm("2026-2", domain.TermDraft)

	t.Run("the director sees every term, whatever its state", func(t *testing.T) {
		got, err := e.svc.ListRelevantTerms(ctx, e.director, nil)
		if err != nil {
			t.Fatal(err)
		}
		ids := termIDs(got)
		if len(got) != 3 || !ids[e.term.ID] || !ids[closed.ID] || !ids[draft.ID] {
			t.Fatalf("director got %d terms", len(got))
		}
		if !e.st.lastScope.All {
			t.Fatal("director scope must be All")
		}
	})
	for name, who := range map[string]iddomain.Principal{"teacher": e.teacher, "tutor": e.tutor, "student": e.student} {
		t.Run(name+" sees only the terms of their own groups", func(t *testing.T) {
			got, err := e.svc.ListRelevantTerms(ctx, who, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || got[0].ID != e.term.ID {
				t.Fatalf("got %+v, want only %s", got, e.term.Name)
			}
			if e.st.lastScope.All {
				t.Fatal("a non-director must never get the All scope")
			}
		})
	}
	for name, who := range map[string]iddomain.Principal{"teacher": e.otherTeacher, "tutor": e.otherTutor, "student": e.otherStudent} {
		t.Run("an unrelated "+name+" gets an empty list, not an error and not an arbitrary term", func(t *testing.T) {
			got, err := e.svc.ListRelevantTerms(ctx, who, nil)
			if err != nil || got == nil || len(got) != 0 {
				t.Fatalf("got %#v, %v", got, err)
			}
		})
	}
	t.Run("a withdrawn enrollment gives no relation", func(t *testing.T) {
		for _, en := range e.st.enrollments {
			if en.StudentID == e.student.UserID {
				en.Status = domain.EnrollmentWithdrawn
			}
		}
		got, err := e.svc.ListRelevantTerms(ctx, e.student, nil)
		if err != nil || len(got) != 0 {
			t.Fatalf("got %v, %v", got, err)
		}
	})
}

func TestListRelevantTermsRefusesAccountsWithoutAcademicRole(t *testing.T) {
	e := newEnv(t)
	for name, p := range map[string]iddomain.Principal{"admin": e.admin, "no roles": {}} {
		if _, err := e.svc.ListRelevantTerms(ctx, p, nil); err == nil {
			t.Errorf("%s: want ErrForbidden, got nil", name)
		} else {
			wantErr(t, err, domain.ErrForbidden)
		}
	}
	// ADMIN who is also a teacher keeps only the teacher relations.
	both := principal(uuid.New(), iddomain.RoleAdmin, iddomain.RoleTeacher)
	if _, err := e.svc.ListRelevantTerms(ctx, both, nil); err != nil {
		t.Fatal(err)
	}
	if e.st.lastScope.All || !e.st.lastScope.Teacher {
		t.Fatalf("scope = %+v", e.st.lastScope)
	}
}

func TestListRelevantTermsStatusFilter(t *testing.T) {
	e := newEnv(t)
	e.groupWithAssignment()
	second := e.otherTerm("2026-1b", domain.TermActive) // a second ACTIVE term must be allowed and returned
	active := domain.TermActive
	got, err := e.svc.ListRelevantTerms(ctx, e.director, &active)
	if err != nil || len(got) != 2 {
		t.Fatalf("both active terms must be listed, got %d (%v)", len(got), err)
	}
	if !termIDs(got)[second.ID] {
		t.Fatal("second active term missing")
	}
	closed := domain.TermClosed
	if got, _ = e.svc.ListRelevantTerms(ctx, e.director, &closed); len(got) != 0 {
		t.Fatalf("no closed terms exist, got %d", len(got))
	}
	bogus := domain.TermStatus("archived")
	_, err = e.svc.ListRelevantTerms(ctx, e.director, &bogus)
	wantErr(t, err, domain.ErrInvalidTermStatus)
}

// The administrative term operations are untouched: being able to READ the relevant terms grants nothing else.
func TestRelevantTermsReadDoesNotOpenAdministrativeTermOperations(t *testing.T) {
	e := newEnv(t)
	e.groupWithAssignment()
	for name, p := range map[string]iddomain.Principal{"teacher": e.teacher, "tutor": e.tutor, "student": e.student, "admin": e.admin} {
		if _, err := e.svc.ListRelevantTerms(ctx, p, nil); name != "admin" && err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		_, err := e.svc.ListTerms(ctx, p)
		wantErr(t, err, domain.ErrForbidden)
		_, err = e.svc.GetTerm(ctx, p, e.term.ID)
		wantErr(t, err, domain.ErrForbidden)
		_, err = e.svc.CreateTerm(ctx, p, CreateTermInput{Name: "x", StartDate: day("2027-01-01"), EndDate: day("2027-05-01")})
		wantErr(t, err, domain.ErrForbidden)
		_, err = e.svc.ActivateTerm(ctx, p, e.term.ID)
		wantErr(t, err, domain.ErrForbidden)
		_, err = e.svc.CloseTerm(ctx, p, e.term.ID)
		wantErr(t, err, domain.ErrForbidden)
	}
}
