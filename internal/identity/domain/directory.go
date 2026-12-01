package domain

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/edutrak/backend/internal/platform/apperr"
	"github.com/google/uuid"
)

// The academic directory is the read-only list of people a DIRECTOR needs to pick from when assigning a
// tutor or a teacher or enrolling a student. It exposes the bare minimum about each account: no e-mail, no
// credentials, no session or security state, and no roles other than the three academic ones (so that, for
// example, holding ADMIN is never revealed through it).

const (
	DirectoryDefaultLimit = 50
	DirectoryMaxLimit     = 200
	// DirectoryMaxQueryLen bounds the free-text search term (in characters).
	DirectoryMaxQueryLen = 100
)

// DirectoryRoles are the only roles the directory lists and returns.
var DirectoryRoles = []Role{RoleTeacher, RoleTutor, RoleStudent}

// IsDirectoryRole reports whether r is one of DirectoryRoles.
func IsDirectoryRole(r Role) bool {
	for _, d := range DirectoryRoles {
		if r == d {
			return true
		}
	}
	return false
}

// DirectoryStatus filters by account state.
type DirectoryStatus string

const (
	DirectoryActive   DirectoryStatus = "active"
	DirectoryInactive DirectoryStatus = "inactive"
	DirectoryAll      DirectoryStatus = "all"
)

var (
	ErrInvalidDirectoryFilter = apperr.New(apperr.KindValidation, "invalid_filter", "invalid filter value")
	ErrInvalidPaging          = apperr.New(apperr.KindValidation, "invalid_paging", "limit must be 1-200 and offset >= 0")
)

// DirectoryEntry is one person of the academic directory.
type DirectoryEntry struct {
	ID                  uuid.UUID
	InstitutionalNumber string
	FirstName           string
	LastName            string
	// Roles holds only the academic roles of the person (subset of DirectoryRoles), in a stable order.
	Roles    []Role
	IsActive bool
}

// DirectoryFilter selects and pages the directory. Build it with Normalize.
type DirectoryFilter struct {
	// Role restricts the list to people holding it. Nil means "any academic role".
	Role *Role
	// Query is a case-insensitive text matched against the name or the institutional number.
	Query  string
	Status DirectoryStatus
	Limit  int
	Offset int
}

// Normalize validates the filter and fills the defaults (active accounts, 50 per page).
// A Limit of 0 means "default"; callers that received an explicit 0 must reject it themselves.
func (f DirectoryFilter) Normalize() (DirectoryFilter, error) {
	if f.Role != nil && !IsDirectoryRole(*f.Role) {
		return f, ErrInvalidDirectoryFilter
	}
	switch f.Status {
	case "":
		f.Status = DirectoryActive
	case DirectoryActive, DirectoryInactive, DirectoryAll:
	default:
		return f, ErrInvalidDirectoryFilter
	}
	f.Query = strings.TrimSpace(f.Query)
	if utf8.RuneCountInString(f.Query) > DirectoryMaxQueryLen {
		return f, ErrInvalidDirectoryFilter
	}
	for _, r := range f.Query {
		if unicode.IsControl(r) {
			return f, ErrInvalidDirectoryFilter
		}
	}
	if f.Limit == 0 {
		f.Limit = DirectoryDefaultLimit
	}
	if f.Limit < 1 || f.Limit > DirectoryMaxLimit || f.Offset < 0 {
		return f, ErrInvalidPaging
	}
	return f, nil
}
