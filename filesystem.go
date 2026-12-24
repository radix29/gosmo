package gosmo

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// filesystem.go exposes the SQL Server host's own filesystem: the directory
// listing, fixed-drive list and existence check behind SMO's
// Server.EnumDirectories/EnumFiles. Every path here is interpreted by the
// *server*, not by the process calling gosmo — the two are routinely
// different machines with different path conventions, which is the whole
// reason these exist rather than the caller using os.ReadDir.

// FileSystemEntry is one file or directory in a server-side directory
// listing. Size and LastModified are zero for entries the server reports
// without them (the xp_dirtree fallback on pre-2017 instances).
type FileSystemEntry struct {
	Name         string
	FullPath     string
	IsDirectory  bool
	Size         int64
	LastModified time.Time
}

// FixedDrive is one fixed drive (a volume, on Windows) visible to the SQL
// Server host. On Linux the server reports the single root filesystem.
type FixedDrive struct {
	Name           string // "C:\" on Windows, "/" on Linux
	Type           string // e.g. "DRIVE_FIXED"
	FreeSpaceBytes int64
}

// EnumFileSystem lists the files and directories directly inside path on the
// server host.
//
// On SQL Server 2017 and later this reads sys.dm_os_enumerate_filesystem,
// which reports sizes and timestamps; anything else uses xp_dirtree, which
// reports names and the file/directory flag only.
//
// The version gate is deliberately positive — the DMV is used only when the
// instance is *known* to be 2017 or later, and an unknown version (no
// ServerInfo loaded, or a major of 0) takes xp_dirtree. xp_dirtree exists on
// every version this library talks to and the DMV does not, so guessing
// toward the DMV turns an unknown pre-2017 instance into a hard failure,
// while guessing toward xp_dirtree costs a known-modern one only its Size
// and LastModified fields. A caller browsing for a path needs the names and
// the directory flag; it can live without the other two. Degrade, don't
// fail.
func (s *Server) EnumFileSystem(ctx context.Context, path string) ([]*FileSystemEntry, error) {
	if strings.TrimSpace(path) == "" {
		return nil, invalidf("gosmo: enumerate filesystem: empty path")
	}
	if !s.EnumFileSystemIsLegacy() {
		return s.enumFileSystemDMF(ctx, path)
	}
	return s.enumFileSystemDirTree(ctx, path)
}

// EnumFileSystemIsLegacy reports whether EnumFileSystem will take the
// xp_dirtree path rather than sys.dm_os_enumerate_filesystem — the same
// positive version gate EnumFileSystem applies, exposed so a caller can
// reason about what it is about to get.
//
// Two things differ on that path and a caller may need to say so: entries carry
// no Size or LastModified, and xp_dirtree returns *no rows and no error* to a
// login that is not sysadmin, which is indistinguishable from an empty
// directory unless the caller knows which path ran.
func (s *Server) EnumFileSystemIsLegacy() bool {
	if s.info == nil {
		return true
	}
	// An Azure edition reports 12 and has the DMF regardless; taking the
	// legacy path there loses Size and LastModified for no reason. See
	// serverMajorVersion (version_gate.go).
	if s.info.IsAzure() {
		return false
	}
	// Positive, unlike every other gate: an unread version (0) takes the
	// legacy path — see EnumFileSystem.
	return !majorKnownAtLeast(s.info.VersionMajor, SQLServer2017)
}

func (s *Server) enumFileSystemDMF(ctx context.Context, path string) ([]*FileSystemEntry, error) {
	// level = 0 is not cosmetic: sys.dm_os_enumerate_filesystem walks the
	// whole subtree under @p1, so without it a listing of C:\ enumerates the
	// entire drive. SQL Server pushes the predicate into the function rather
	// than filtering afterwards — verified on 17.0.1125.2, where
	// 'C:\Program Files\Microsoft SQL Server' returned 3091 rows in 2.1s
	// unfiltered and 6 rows in 0.6s with this WHERE clause.
	const q = `
	SELECT full_filesystem_path, file_or_directory_name, is_directory,
	       size_in_bytes, last_write_time
	FROM   sys.dm_os_enumerate_filesystem(@p1, '*')
	WHERE  level = 0`

	rows, err := s.query(ctx, q, path)
	return scanRows(rows, err, fmt.Sprintf("enumerate filesystem %q", path), func(scan func(...any) error) (*FileSystemEntry, error) {
		e := &FileSystemEntry{}
		var full, name sql.NullString
		var isDir sql.NullInt64
		var size sql.NullInt64
		var mod sql.NullTime
		if err := scan(&full, &name, &isDir, &size, &mod); err != nil {
			return nil, err
		}
		e.Name = name.String
		e.FullPath = full.String
		e.IsDirectory = isDir.Int64 == 1
		e.Size = size.Int64
		e.LastModified = mod.Time
		return e, nil
	})
}

// enumFileSystemDirTree is the pre-2017 fallback. xp_dirtree's third
// argument asks for the file/directory flag; depth 1 keeps it to the
// immediate children.
func (s *Server) enumFileSystemDirTree(ctx context.Context, path string) ([]*FileSystemEntry, error) {
	rows, err := s.query(ctx, "EXEC master.dbo.xp_dirtree @p1, 1, 1", path)
	dir := strings.TrimRight(path, `/\`) + serverPathSeparator(path)
	return scanRows(rows, err, fmt.Sprintf("enumerate filesystem %q", path), func(scan func(...any) error) (*FileSystemEntry, error) {
		var name sql.NullString
		var depth, isFile sql.NullInt64
		err := scan(&name, &depth, &isFile)
		return &FileSystemEntry{
			Name:        name.String,
			FullPath:    dir + name.String,
			IsDirectory: isFile.Int64 != 1,
		}, err
	})
}

// FixedDrives returns the fixed drives visible to the SQL Server host.
//
// It reads sys.dm_os_enumerate_fixed_drives on SQL Server 2017 and later, and
// falls back to xp_fixeddrives — which reports the drive letter and free
// megabytes only — on 2016. The DMV is documented from 2017; it was gated at
// 2019 until a live check (2026-10-21) found it answering on 14.0.2140.2 and
// missing (Msg 208) on 13.0.6500.1.
//
// The fallback is Windows-only: xp_fixeddrives does not exist on SQL Server
// on Linux, so a 2016 Linux instance returns an error here rather than
// the single root filesystem FixedDrive documents. That is deliberate rather
// than unnoticed — a Linux host has no drive list to browse, and goSSMS's
// file dialog only asks for one when a path walks above a root, which
// "/"-separated paths never do (PosixPathRules.Parent("/") == "/"). Do not
// "fix" it by synthesizing a "/" entry; there is no caller that would see it.
func (s *Server) FixedDrives(ctx context.Context) ([]*FixedDrive, error) {
	// before, not info.VersionMajor: an Azure edition has
	// sys.dm_os_enumerate_fixed_drives despite reporting 12.
	if s.before(SQLServer2017) {
		return s.fixedDrivesXP(ctx)
	}

	const q = `
	SELECT fixed_drive_path, drive_type_desc, free_space_in_bytes
	FROM   sys.dm_os_enumerate_fixed_drives`

	rows, err := s.query(ctx, q)
	return scanRows(rows, err, "enumerate fixed drives", func(scan func(...any) error) (*FixedDrive, error) {
		var name, typ sql.NullString
		var free sql.NullInt64
		if err := scan(&name, &typ, &free); err != nil {
			return nil, err
		}
		return &FixedDrive{Name: name.String, Type: typ.String, FreeSpaceBytes: free.Int64}, nil
	})
}

func (s *Server) fixedDrivesXP(ctx context.Context) ([]*FixedDrive, error) {
	rows, err := s.query(ctx, "EXEC master.dbo.xp_fixeddrives")
	return scanRows(rows, err, "enumerate fixed drives", func(scan func(...any) error) (*FixedDrive, error) {
		var letter sql.NullString
		var freeMB sql.NullInt64
		if err := scan(&letter, &freeMB); err != nil {
			return nil, err
		}
		return &FixedDrive{
			Name:           letter.String + `:\`,
			Type:           "DRIVE_FIXED",
			FreeSpaceBytes: freeMB.Int64 * 1024 * 1024,
		}, nil
	})
}

// FileSystemExists reports whether path exists on the server host and
// whether it is a directory. A path that doesn't exist is not an error:
// exists is false and err is nil.
func (s *Server) FileSystemExists(ctx context.Context, path string) (exists, isDirectory bool, err error) {
	if strings.TrimSpace(path) == "" {
		return false, false, nil
	}
	// xp_fileexist reports a directory as "File Exists" = 0 with "File is a
	// Directory" = 1, so the two columns have to be OR-ed rather than the
	// first one taken as the answer.
	rows, err := s.query(ctx, "EXEC master.dbo.xp_fileexist @p1", path)
	if err != nil {
		return false, false, fmt.Errorf("gosmo: file exists %q: %w", path, err)
	}
	defer rows.Close()

	var fileExists, isDir, parentExists sql.NullInt64
	if rows.Next() {
		if err := rows.Scan(&fileExists, &isDir, &parentExists); err != nil {
			return false, false, fmt.Errorf("gosmo: file exists %q: %w", path, err)
		}
	}
	if err := rows.Err(); err != nil {
		return false, false, fmt.Errorf("gosmo: file exists %q: %w", path, err)
	}
	return fileExists.Int64 == 1 || isDir.Int64 == 1, isDir.Int64 == 1, nil
}
