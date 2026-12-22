package gosmo

import (
	"context"
	"regexp"
	"sync"
)

// BuiltinPermission is one class/permission pair from sys.fn_builtin_permissions.
// The catalog describes the engine's permission vocabulary, not the caller's
// grants; some entries may be unavailable on the current service or securable.
type BuiltinPermission struct {
	Class string
	Name  string
}

// BuiltinPermissions returns the engine's permission vocabulary, including
// names introduced after this library's write allowlists. SQL Server and Azure
// SQL support this catalog; Fabric Warehouse does not.
func (s *Server) BuiltinPermissions(ctx context.Context) ([]BuiltinPermission, error) {
	const q = `SELECT class_desc, permission_name
FROM sys.fn_builtin_permissions(DEFAULT)
ORDER BY class_desc, permission_name`
	rows, err := s.query(ctx, q)
	return scanRows(rows, err, "builtin permissions", func(scan func(...any) error) (BuiltinPermission, error) {
		var p BuiltinPermission
		err := scan(&p.Class, &p.Name)
		return p, err
	})
}

// builtinPermissionCache holds this instance's sys.fn_builtin_permissions as
// class -> name set. A failed read is not cached.
type builtinPermissionCache struct {
	mu    sync.Mutex
	names map[string]map[string]bool
}

// builtinPermissionName is the shape of every name in the catalog: upper-case
// words separated by single spaces. A name is spliced into GRANT/DENY/REVOKE
// only if it has this shape and the catalog lists it, so the fallback below
// cannot carry anything but a permission keyword.
var builtinPermissionName = regexp.MustCompile(`^[A-Z]+( [A-Z]+)*$`)

// builtinPermissionKnown reports whether this instance's
// sys.fn_builtin_permissions lists name for class (a class_desc such as
// SERVER, DATABASE or SCHEMA). It backs the static allowlists, which cannot
// keep up with every version (GSMO-39): a permission a newer engine added —
// or one the catalog already shows granted, which REVOKE must be able to
// remove — is accepted on the instance that knows it. The catalog is read
// once per Server.
func (s *Server) builtinPermissionKnown(ctx context.Context, class, name string) (bool, error) {
	if !builtinPermissionName.MatchString(name) {
		return false, nil
	}
	s.builtinPerms.mu.Lock()
	defer s.builtinPerms.mu.Unlock()
	if s.builtinPerms.names == nil {
		all, err := s.BuiltinPermissions(ctx)
		if err != nil {
			return false, err
		}
		m := map[string]map[string]bool{}
		for _, p := range all {
			if m[p.Class] == nil {
				m[p.Class] = map[string]bool{}
			}
			m[p.Class][p.Name] = true
		}
		s.builtinPerms.names = m
	}
	return s.builtinPerms.names[class][name], nil
}

// builtinClass is the fn_builtin_permissions class_desc whose names may
// stand in for c's allowlist, or "" for a class that keeps its static list
// only: an object class's catalog names (OBJECT) are not all valid on every
// kind of object, so they are no evidence for a particular one.
func (c SecurableClass) builtinClass() string {
	switch c {
	case SecurableServer:
		return "SERVER"
	case SecurableDatabase:
		return "DATABASE"
	case SecurableSchema:
		return "SCHEMA"
	}
	return ""
}

// builtinKnown is Securable.check's catalog fallback for class on s: nil for
// a class without a builtinClass or a Server with no pool to read it from, and false for a name when the catalog
// cannot be read, so the static allowlist then decides alone.
func (s *Server) builtinKnown(ctx context.Context, class SecurableClass) func(string) bool {
	bc := class.builtinClass()
	if s == nil || s.db == nil || bc == "" {
		return nil
	}
	return func(name string) bool {
		ok, err := s.builtinPermissionKnown(ctx, bc, name)
		return err == nil && ok
	}
}
