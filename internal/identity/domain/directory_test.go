package domain

import (
	"errors"
	"strings"
	"testing"
)

func TestDirectoryFilterNormalize(t *testing.T) {
	teacher, admin, director := RoleTeacher, RoleAdmin, RoleDirector

	t.Run("defaults: active accounts, 50 per page, no role", func(t *testing.T) {
		f, err := DirectoryFilter{}.Normalize()
		if err != nil {
			t.Fatal(err)
		}
		if f.Status != DirectoryActive || f.Limit != DirectoryDefaultLimit || f.Offset != 0 || f.Role != nil || f.Query != "" {
			t.Fatalf("unexpected defaults: %+v", f)
		}
	})
	t.Run("the query is trimmed", func(t *testing.T) {
		f, err := DirectoryFilter{Query: "  ana  "}.Normalize()
		if err != nil || f.Query != "ana" {
			t.Fatalf("got %q, %v", f.Query, err)
		}
	})
	t.Run("valid combinations pass", func(t *testing.T) {
		for _, f := range []DirectoryFilter{
			{Role: &teacher, Status: DirectoryAll, Limit: DirectoryMaxLimit, Offset: 10},
			{Status: DirectoryInactive, Limit: 1},
			{Query: strings.Repeat("ñ", DirectoryMaxQueryLen)},
		} {
			if _, err := f.Normalize(); err != nil {
				t.Errorf("%+v: %v", f, err)
			}
		}
	})
	t.Run("invalid filters are rejected with invalid_filter", func(t *testing.T) {
		bogus := Role("SUPERUSER")
		for name, f := range map[string]DirectoryFilter{
			"admin role is not a directory role":    {Role: &admin},
			"director role is not a directory role": {Role: &director},
			"unknown role":                          {Role: &bogus},
			"unknown status":                        {Status: "deleted"},
			"query too long":                        {Query: strings.Repeat("a", DirectoryMaxQueryLen+1)},
			"control character in query":            {Query: "ana\x00"},
			"newline in query":                      {Query: "ana\npérez"},
		} {
			_, err := f.Normalize()
			if !errors.Is(err, ErrInvalidDirectoryFilter) {
				t.Errorf("%s: got %v, want ErrInvalidDirectoryFilter", name, err)
			}
		}
	})
	t.Run("invalid paging is rejected with invalid_paging", func(t *testing.T) {
		for name, f := range map[string]DirectoryFilter{
			"negative limit":  {Limit: -1},
			"limit too large": {Limit: DirectoryMaxLimit + 1},
			"negative offset": {Offset: -1},
		} {
			_, err := f.Normalize()
			if !errors.Is(err, ErrInvalidPaging) {
				t.Errorf("%s: got %v, want ErrInvalidPaging", name, err)
			}
		}
	})
}

func TestIsDirectoryRole(t *testing.T) {
	for _, r := range []Role{RoleTeacher, RoleTutor, RoleStudent} {
		if !IsDirectoryRole(r) {
			t.Errorf("%s should be listed", r)
		}
	}
	for _, r := range []Role{RoleAdmin, RoleDirector, Role(""), Role("teacher")} {
		if IsDirectoryRole(r) {
			t.Errorf("%q must not be listed", r)
		}
	}
}
